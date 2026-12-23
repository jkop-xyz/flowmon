package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// The day operations (flowdata.Days). A day of a Table is one ClickHouse partition.

// partitionIDPattern is what a day's partition id looks like. Ids are spliced into DROP and
// REPLACE statements, which take no parameters, so nothing else gets through.
var partitionIDPattern = regexp.MustCompile(`^[0-9]{8}$`)

// exportBatch is the most rows an export asks the server for in one block, and yields at
// once. A few blocks of each export wait in memory while what it feeds is busy, for every
// Table of a day at once (Router.copyDay). A variable so tests can lower it.
var exportBatch = 10_000

// loadChunk is the most rows one insert of a day operation carries.
const loadChunk = 50_000

func (s *Store) spec(t flowdata.Table) (*spec, error) {
	sp, ok := specByTable[t]
	if !ok {
		return nil, fmt.Errorf("unknown table %q", t)
	}
	return sp, nil
}

// partitions lists the ids of the partitions of table name that hold rows, oldest first.
// A dropped partition leaves empty active parts that the server removes later.
func (s *Store) partitions(ctx context.Context, name string) ([]string, error) {
	rows, err := s.read.Query(s.rctx(ctx), `SELECT DISTINCT partition FROM system.parts WHERE database = ? AND table = ? AND active AND rows > 0 ORDER BY partition`, s.db, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Days lists the days a partition of t exists for.
func (s *Store) Days(ctx context.Context, t flowdata.Table) ([]time.Time, error) {
	sp, err := s.spec(t)
	if err != nil {
		return nil, err
	}
	ids, err := s.partitions(ctx, sp.name)
	if err != nil {
		return nil, err
	}
	var out []time.Time
	seen := map[time.Time]bool{}
	for _, id := range ids {
		d, err := time.Parse("20060102", id)
		if err != nil {
			return nil, fmt.Errorf("Flow Data: partition %q of %s is not a day", id, sp.name)
		}
		d = d.UTC()
		if sp.months {
			// A month of hour tables is one partition in the DuckDB engine: every day of it counts.
			first := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
			for x := first; x.Month() == first.Month(); x = x.AddDate(0, 0, 1) {
				if !seen[x] {
					seen[x] = true
					out = append(out, x)
				}
			}
			continue
		}
		out = append(out, d)
	}
	sortTimes(out)
	return out, nil
}

// Counts says whether t has a Flow, or a poll, in a bucket in [from, to).
func (s *Store) Counts(ctx context.Context, t flowdata.Table, from, to time.Time) (bool, error) {
	what := "flows"
	switch t {
	case flowdata.TableIfaceHour:
		what = "seconds"
	case flowdata.TableHealthHour:
		what = "n"
	case flowdata.TableRollupMinute, flowdata.TableRollupHour, flowdata.TableDomainMinute, flowdata.TableDomainHour:
	default:
		return false, fmt.Errorf("%s doesn't say what it counts", t)
	}
	sp, err := s.spec(t)
	if err != nil {
		return false, err
	}
	var n uint64
	err = s.read.QueryRow(s.rctx(ctx), `SELECT count() FROM (SELECT 1 FROM `+s.table(sp)+` WHERE `+rollupRange(from, to)+` AND `+what+` > 0 LIMIT 1)`).Scan(&n)
	return n > 0, err
}

func sortTimes(ts []time.Time) {
	for i := 1; i < len(ts); i++ {
		for j := i; j > 0 && ts[j].Before(ts[j-1]); j-- {
			ts[j], ts[j-1] = ts[j-1], ts[j]
		}
	}
}

// CountDay counts the rows of day. Partial rows of an aggregating table are counted once
// per key, so the count is exact even before they are merged.
func (s *Store) CountDay(ctx context.Context, t flowdata.Table, day time.Time) (int64, error) {
	sp, err := s.spec(t)
	if err != nil {
		return 0, err
	}
	list, group := sp.selectRows()
	q := `SELECT count() FROM ` + s.table(sp) + ` WHERE _partition_id = ?`
	if group != "" {
		_ = list
		q = `SELECT count() FROM (SELECT 1 FROM ` + s.table(sp) + ` WHERE _partition_id = ? GROUP BY ` + group + `)`
	}
	var n uint64
	if err := s.long.QueryRow(ctx, chconn.Count, q, partitionID(day)).Scan(&n); err != nil {
		return 0, err
	}
	return int64(n), nil
}

// ExportDay streams the rows of day.
func (s *Store) ExportDay(ctx context.Context, t flowdata.Table, day time.Time, yield func([]flowdata.Row) error) error {
	sp, err := s.spec(t)
	if err != nil {
		return err
	}
	list, group := sp.selectRows()
	q := `SELECT ` + list + ` FROM ` + s.table(sp) + ` WHERE _partition_id = ?`
	if group != "" {
		q += ` GROUP BY ` + group
	}
	rows, err := s.long.Query(exportCtx(ctx), chconn.Export, q, partitionID(day))
	if err != nil {
		return fmt.Errorf("exporting %s: %w", sp.name, err)
	}
	defer rows.Close()
	batch := make([]flowdata.Row, 0, exportBatch)
	for rows.Next() {
		hs := make([]any, len(sp.cols))
		for i, c := range sp.cols {
			hs[i] = holder(c.kind)
		}
		if err := rows.Scan(hs...); err != nil {
			return err
		}
		row := make(flowdata.Row, len(hs))
		for i, c := range sp.cols {
			row[i] = value(c.kind, hs[i])
		}
		batch = append(batch, row)
		if len(batch) == exportBatch {
			if err := yield(batch); err != nil {
				return err
			}
			batch = make([]flowdata.Row, 0, exportBatch)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		return yield(batch)
	}
	return nil
}

// load inserts a stream of rows into table name, one insert per batch the stream yields.
func (s *Store) load(ctx context.Context, name string, sp *spec, rows flowdata.Rows) error {
	return rows(func(batch []flowdata.Row) error {
		// A stream may yield a whole day in one batch; the server holds an insert block in memory.
		for len(batch) > 0 {
			n := min(len(batch), loadChunk)
			if err := s.insert(ctx, name, sp, batch[:n]); err != nil {
				return err
			}
			batch = batch[n:]
		}
		return nil
	})
}

func (s *Store) insert(ctx context.Context, name string, sp *spec, batch []flowdata.Row) error {
	return s.insertToken(ctx, name, sp, batch, "")
}

// errBadRow is a row that doesn't fit its table, which no retry fixes.
type errBadRow struct{ err error }

func (e errBadRow) Error() string { return e.err.Error() }
func (e errBadRow) Unwrap() error { return e.err }

// retryWait is how long the first retry of an insert waits; each one waits twice as long.
var retryWait = 250 * time.Millisecond

const insertTries = 4

// insertToken inserts a batch. With a token the insert is idempotent: the server drops a
// block it has already stored under the same token (the table's non_replicated_deduplication_window),
// so a failed insert is retried with backoff, as long as ctx allows, without counting
// anything twice. A token must name this batch and this table: reusing it for other rows
// drops them.
func (s *Store) insertToken(ctx context.Context, name string, sp *spec, batch []flowdata.Row, token string) error {
	ictx := insertCtx(ctx)
	if token != "" {
		ictx = ch.Context(ctx, ch.WithSettings(ch.Settings{"max_partitions_per_insert_block": 0, "insert_deduplication_token": token}))
	} else {
		// Without a token the server would compare the block's content with its last inserts
		// and drop one that matches, which is wrong for an insert that is meant to add: an
		// import of rows the table had, or a rebuild after a delete.
		ictx = ch.Context(ctx, ch.WithSettings(ch.Settings{"max_partitions_per_insert_block": 0, "insert_deduplicate": 0}))
	}
	var err error
	wait := retryWait
	for try := 0; ; try++ {
		if err = s.insertOnce(ictx, name, sp, batch); err == nil {
			return nil
		}
		var bad errBadRow
		if token == "" || errors.As(err, &bad) || try+1 >= insertTries || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait *= 2
	}
}

func (s *Store) insertOnce(ctx context.Context, name string, sp *spec, batch []flowdata.Row) error {
	// The day operations have no deadline. Without one the driver limits only the wait for
	// the answer, not the sending, which can stand still for as long as TCP tries.
	ctx, cancel := context.WithTimeout(ctx, flowdata.WriteTimeout)
	defer cancel()
	if s.beforeInsert != nil {
		if err := s.beforeInsert(sp.name); err != nil {
			return err
		}
	}
	b, err := s.write.PrepareBatch(ctx, `INSERT INTO `+name+` (`+sp.colNames()+`)`)
	if err != nil {
		return err
	}
	for _, r := range batch {
		if err := appendRow(b, sp.cols, r); err != nil {
			_ = b.Abort()
			return errBadRow{fmt.Errorf("inserting into %s: %w", sp.name, err)}
		}
	}
	return b.Send()
}

// markDirty remembers that a partition of an aggregating table has partial rows to merge.
func (s *Store) markDirty(sp *spec, id string) {
	if sp.agg == nil {
		return
	}
	s.mu.Lock()
	s.dirty[dirtyKey{sp.name, id}] = time.Now()
	s.mu.Unlock()
}

// ImportDay adds rows to day.
func (s *Store) ImportDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	sp, err := s.spec(t)
	if err != nil {
		return err
	}
	if err := s.owned(); err != nil {
		return err
	}
	if t == flowdata.TableSNMPHour {
		return s.importSNMPHours(ctx, sp, rows)
	}
	unlock, err := s.lockShared(ctx, []dayKey{{sp.name, partitionID(day)}})
	if err != nil {
		return err
	}
	defer unlock()
	err = s.load(ctx, s.table(sp), sp, rows)
	s.afterImport(t, day)
	if err == nil {
		s.markDirty(sp, partitionID(day))
	}
	return err
}

// afterImport marks what the engine keeps about a table that rows were added to.
func (s *Store) afterImport(t flowdata.Table, day time.Time) {
	if t == flowdata.TableFlows {
		s.markTopDirtyFrom(dayStart(day))
	}
}

// ReplaceDay makes day exactly rows. The rows are built in a staging table of this call and the day's partition is swapped for it in one step, so readers see the old day or the
// new one. A stream that fails leaves the day as it was.
func (s *Store) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	sp, err := s.spec(t)
	if err != nil {
		return err
	}
	if err := s.owned(); err != nil {
		return err
	}
	if t == flowdata.TableSNMPHour {
		// SNMP hours import by replacing the hours they name, which is what a day of them is.
		defer s.afterImport(t, day)
	}
	id := partitionID(day)
	// Nothing may be written into the day between the stream's first read and the swap.
	unlock, err := s.lockDays(ctx, dayKey{sp.name, id})
	if err != nil {
		return err
	}
	defer unlock()
	done, err := s.stageMu.take(ctx)
	if err != nil {
		return err
	}
	defer done()
	stg, err := s.stage(ctx, sp.name)
	if err != nil {
		return err
	}
	defer s.dropStage(stg)
	if err := s.load(ctx, stg, sp, rows); err != nil {
		return err
	}
	return s.swapDay(ctx, t, sp, day, stg)
}

// swapDay makes the rows of the staging table stg the day, which is held exclusively.
func (s *Store) swapDay(ctx context.Context, t flowdata.Table, sp *spec, day time.Time, stg string) error {
	id := partitionID(day)
	// Rows that belong to other days would be ignored by the swap; say so instead.
	var total, inDay uint64
	if err := s.long.QueryRow(ctx, chconn.Count, `SELECT count(), countIf(_partition_id = ?) FROM `+stg, id).Scan(&total, &inDay); err != nil {
		return err
	}
	if total != inDay {
		return fmt.Errorf("replacing %s of %s: %d of %d rows belong to other days", sp.name, id, total-inDay, total)
	}
	if err := s.swapPartition(ctx, dayKey{sp.name, id}, sp.name, id, stg); err != nil {
		return err
	}
	if t == flowdata.TableDNS {
		if err := s.rebuildDNSNames(ctx, id); err != nil {
			return err
		}
	}
	s.afterImport(t, day)
	s.markDirty(sp, id)
	return nil
}

// RewriteDay passes day through rw while writes to it go on. The day is held exclusively
// only while the export of its rows begins, which is when ClickHouse chooses the parts it
// reads, and for the last step. Rows written in between are kept in memory (arrivals) and
// staged after each batch of the export, so few are left for that step.
func (s *Store) RewriteDay(ctx context.Context, t flowdata.Table, day time.Time, rw flowdata.Rewrite) error {
	sp, err := s.spec(t)
	if err != nil {
		return err
	}
	if err := s.owned(); err != nil {
		return err
	}
	done, err := s.rewriteMu.take(ctx)
	if err != nil {
		return err
	}
	defer done()
	// It holds no stageMu, which is taken after a day's lock and would have to come before.
	stg, err := s.stage(ctx, sp.name)
	if err != nil {
		return err
	}
	defer s.dropStage(stg)

	key := dayKey{sp.name, partitionID(day)}
	unlock, err := s.lockDays(ctx, key)
	if err != nil {
		return err
	}
	unlock = sync.OnceFunc(unlock)
	defer unlock()
	had, err := s.hasDay(ctx, sp, key.id)
	if err != nil {
		return err
	}
	arrival := s.arrivals.Begin(key)
	defer s.arrivals.End(key)
	err = s.ExportDay(ctx, t, day, func(batch []flowdata.Row) error {
		unlock() // the export has begun
		batch, err := rw.Rows(batch)
		if err != nil {
			return err
		}
		return s.insertAll(ctx, stg, sp, append(batch, rw.Arrived(arrival.Take())...))
	})
	if err != nil {
		return err
	}
	unlock()
	rows := rw.Arrived(arrival.Take())
	if rw.Add != nil {
		rows = append(rows, rw.Add(false)...)
	}
	if err := s.insertAll(ctx, stg, sp, rows); err != nil {
		return err
	}

	// The Domain Rollup builder waits until names given to the old rows are on the new ones.
	domainsDone, err := s.domainMu.take(ctx)
	if err != nil {
		return err
	}
	defer domainsDone()
	swapErr := s.swapRewritten(ctx, t, sp, day, stg, had, arrival, rw)
	if swapErr != nil && chconn.Answered(swapErr) {
		return swapErr
	}
	// Without an answer the new rows may be in all the same, so they get their names too.
	if since, name := arrival.Fill(); name != nil {
		if _, err := s.FillDomains(ctx, since, name); err != nil && swapErr == nil {
			return fmt.Errorf("naming the Flows of %s again: %w", key.id, err)
		}
	}
	return swapErr
}

// swapRewritten is the last step of RewriteDay.
func (s *Store) swapRewritten(ctx context.Context, t flowdata.Table, sp *spec, day time.Time, stg string, had bool, arrival *flowdata.Arrival, rw flowdata.Rewrite) error {
	key := dayKey{sp.name, partitionID(day)}
	unlock, err := s.lockDays(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	last := rw.Arrived(arrival.Take())
	if rw.Add != nil {
		last = append(last, rw.Add(true)...)
	}
	if has, err := s.hasDay(ctx, sp, key.id); err != nil || had && !has {
		return err // the day was dropped meanwhile, and stays dropped
	}
	if err := s.insertAll(ctx, stg, sp, last); err != nil {
		return err
	}
	return s.swapDay(ctx, t, sp, day, stg)
}

func (s *Store) hasDay(ctx context.Context, sp *spec, id string) (bool, error) {
	ids, err := s.partitions(ctx, sp.name)
	return slices.Contains(ids, id), err
}

// insertAll inserts rows into table name, a chunk at a time.
func (s *Store) insertAll(ctx context.Context, name string, sp *spec, rows []flowdata.Row) error {
	return s.load(ctx, name, sp, func(yield func([]flowdata.Row) error) error { return yield(rows) })
}

// Follow calls see with the Flows of every Write that lands, while it holds its days.
func (s *Store) Follow(see func([]flow.Flow)) (stop func()) { return s.arrivals.Follow(see) }

// stage makes an empty staging table shaped like table name, for one use.
func (s *Store) stage(ctx context.Context, name string) (string, error) {
	s.mu.Lock()
	left := s.leftover
	s.leftover = nil
	s.mu.Unlock()
	for _, stg := range left {
		s.dropStage(stg)
	}
	stg := s.stagingName(name)
	if err := s.long.Exec(ctx, chconn.Build, `CREATE TABLE `+stg+` AS `+s.qual(name)); err != nil {
		s.dropStage(stg) // the server may have made it and not said so
		return "", fmt.Errorf("staging %s: %w", name, err)
	}
	return stg, nil
}

// dropStage removes a staging table and frees its space. One that can't be dropped now is
// tried again at the next use of a staging table.
func (s *Store) dropStage(stg string) {
	s.mu.Lock()
	for _, p := range s.unsettled {
		if p.stg == stg {
			s.mu.Unlock()
			return // settle drops it
		}
	}
	s.mu.Unlock()
	err := s.long.DropStaging(context.Background(), stg, true)
	if err != nil && s.owned() == nil {
		s.mu.Lock()
		s.leftover = append(s.leftover, stg)
		s.mu.Unlock()
	}
}

// swapPartition replaces partition id of table name with stg's rows (none: the partition is
// dropped). day is the lock that keeps writes out of the partition, held exclusively.
func (s *Store) swapPartition(ctx context.Context, day dayKey, name, id, stg string) error {
	if err := s.swap(ctx, day, name, id, `REPLACE PARTITION ID '`+id+`' FROM `+stg, stg); err != nil {
		return fmt.Errorf("replacing %s of %s: %w", name, id, err)
	}
	return nil
}

// dropPartition drops partition id of table name. day is as for swapPartition.
func (s *Store) dropPartition(ctx context.Context, day dayKey, name, id string) error {
	if err := s.swap(ctx, day, name, id, `DROP PARTITION ID '`+id+`'`, ""); err != nil {
		return fmt.Errorf("dropping %s of %s: %w", name, id, err)
	}
	return nil
}

// unsettledSwap is a swap that got no answer: its statement, and the staging table it reads.
type unsettledSwap struct{ stmt, stg string }

func (s *Store) swap(ctx context.Context, day dayKey, name, id, change, stg string) error {
	if !partitionIDPattern.MatchString(id) {
		return fmt.Errorf("partition id %q is not a day", id)
	}
	// What led here may have taken hours, in which another Flowmon can have taken over.
	if err := s.owned(); err != nil {
		return err
	}
	stmt := `ALTER TABLE ` + s.qual(name) + ` ` + change + chconn.AnySize
	err := s.long.Exec(ctx, chconn.Swap, stmt)
	if err != nil && !chconn.Answered(err) {
		s.mu.Lock()
		s.unsettled[day] = unsettledSwap{stmt, stg}
		s.mu.Unlock()
	}
	return err
}

// settle waits until the server is done with the last swap of day, if that got no answer.
// Whether it took place then no longer matters: the day is whole either way, and what is
// written from now on stays. The caller holds the day, shared or not, so nothing is written
// to it or swapped into it meanwhile.
func (s *Store) settle(ctx context.Context, day dayKey) error {
	for warn := time.Now().Add(settleWarn); ; {
		s.mu.Lock()
		p, ok := s.unsettled[day]
		s.mu.Unlock()
		if !ok {
			return nil
		}
		// An error is no answer either. Writes wait for a server that fails.
		running, err := s.runs(ctx, p)
		if err == nil && !running {
			s.mu.Lock()
			delete(s.unsettled, day)
			s.mu.Unlock()
			return nil
		}
		if time.Now().After(warn) {
			warn = time.Now().Add(settleWarn)
			slog.Warn("Flows wait until the ClickHouse server is done replacing or dropping a day", "table", day.table, "day", day.id, "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settlePoll):
		}
	}
}

// settlePoll is how long settle waits before it asks the server again.
const settlePoll = 250 * time.Millisecond

// settleWarn is how often settle says that it waits. A variable so tests can shorten it.
var settleWarn = time.Minute

func (s *Store) runs(ctx context.Context, p unsettledSwap) (bool, error) {
	if p.stg != "" {
		// Without its staging table, a swap that hasn't reached the server yet fails there. One
		// that is running keeps the rows it reads.
		if err := s.long.DropStaging(ctx, p.stg, false); err != nil {
			return true, err
		}
	}
	return chconn.SwapRunning(s.rctx(ctx), s.read, p.stmt)
}

// DropDay drops day, and says whether it freed a partition. A raw day's daily Top Remote
// IPs list is built first. Hour tables go with the last day of their month, as in the
// DuckDB engine, where a month is one table.
func (s *Store) DropDay(ctx context.Context, t flowdata.Table, day time.Time) (bool, error) {
	sp, err := s.spec(t)
	if err != nil {
		return false, err
	}
	if err := s.owned(); err != nil {
		return false, err
	}
	day = dayStart(day)
	ids, err := s.partitions(ctx, sp.name)
	if err != nil {
		return false, err
	}
	has := func(id string) bool {
		for _, p := range ids {
			if p == id {
				return true
			}
		}
		return false
	}
	// Nothing may be written into, or swapped for, the partitions that go.
	key := dayKey{sp.name, partitionID(day)}
	lockKeys := []dayKey{key}
	if sp.months && day.AddDate(0, 0, 1).Day() == 1 {
		for _, id := range ids {
			if strings.HasPrefix(id, day.Format("200601")) {
				lockKeys = append(lockKeys, dayKey{sp.name, id})
			}
		}
	}
	unlock, err := s.lockDays(ctx, lockKeys...)
	if err != nil {
		return false, err
	}
	defer unlock()
	switch {
	case sp.months:
		if day.AddDate(0, 0, 1).Day() != 1 {
			return false, nil
		}
		prefix := day.Format("200601")
		dropped := false
		for _, id := range ids {
			if strings.HasPrefix(id, prefix) {
				if err := s.dropPartition(ctx, dayKey{sp.name, id}, sp.name, id); err != nil {
					return dropped, err
				}
				dropped = true
			}
		}
		return dropped, nil
	case t == flowdata.TableTopRemoteHour || t == flowdata.TableTopRemoteDay:
		if !has(partitionID(day)) {
			return false, nil
		}
		if err := s.dropPartition(ctx, key, sp.name, key.id); err != nil {
			return false, err
		}
		return true, s.forgetTopRemote(ctx, t, day)
	case t == flowdata.TableFlows:
		if !has(partitionID(day)) {
			return false, nil
		}
		if err := s.buildDayTopBeforeDrop(ctx, day); err != nil {
			return false, err
		}
	}
	if !has(partitionID(day)) {
		return false, nil
	}
	if t == flowdata.TableDNS {
		if err := s.dropPartition(ctx, key, tblDNSNames, key.id); err != nil {
			return false, err
		}
	}
	return true, s.dropPartition(ctx, key, sp.name, key.id)
}

// NewestReceived is the latest arrival time of any stored raw Flow.
func (s *Store) NewestReceived(ctx context.Context) (time.Time, error) {
	var newest time.Time
	var n uint64
	err := s.long.QueryRow(ctx, chconn.Count, `SELECT count(), max(received) FROM `+s.table(specByTable[flowdata.TableFlows])).Scan(&n, &newest)
	if err != nil {
		return time.Time{}, fmt.Errorf("finding the newest stored arrival: %w", err)
	}
	if n == 0 {
		return time.Time{}, nil
	}
	return newest.UTC(), nil
}

// Size is the bytes the Flow Data's active parts take. Parts of a dropped day leave the
// count at once.
func (s *Store) Size(ctx context.Context) (int64, error) {
	names := []string{"'" + tblASN + "'", "'" + tblSeen + "'", "'" + tblMarker + "'", "'" + tblBuilt + "'", "'" + tblDNSNames + "'"}
	for _, sp := range specs {
		names = append(names, "'"+sp.name+"'")
	}
	var n uint64
	err := s.read.QueryRow(s.rctx(ctx), `SELECT sum(bytes_on_disk) FROM system.parts WHERE database = ? AND active AND table IN (`+strings.Join(names, ", ")+`)`, s.db).Scan(&n)
	return int64(n), err
}
