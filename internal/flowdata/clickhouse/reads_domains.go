package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// TopDomains ranks Registrable Domains by bytes. Ranges of a day or more are answered from
// hour Domain Rollups, shorter ones from minute ones.
func (s *Store) TopDomains(ctx context.Context, q flowdata.DomainQuery) (flowdata.DomainResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.DomainResult{}, flowdata.ErrInvalidRange
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, flowdata.MaxTopLimit)
	g, source, t := flowdata.Minute, flowdata.SourceMinute, flowdata.TableDomainMinute
	if q.To.Sub(q.From) >= 24*time.Hour {
		g, source, t = flowdata.Hour, flowdata.SourceHour, flowdata.TableDomainHour
	}
	from, to := q.From.UTC().Truncate(g.Bucket()), q.To.UTC()
	res := flowdata.DomainResult{From: from, To: to, Source: source, Items: []flowdata.DomainItem{}}
	if built, err := s.DomainRollupsBuilt(ctx); err != nil {
		return res, err
	} else if !built.IsZero() {
		res.CountedThrough = &built
	}
	tbl := s.table(specByTable[t])

	var rows uint64
	var since time.Time
	if err := s.read.QueryRow(s.rctx(ctx), `SELECT count(), min(bucket) FROM `+tbl).Scan(&rows, &since); err != nil {
		return res, err
	}
	if rows == 0 {
		return res, nil
	}
	since = since.UTC()
	res.Since = &since

	// Partial rows of the table the server hasn't merged yet are summed as well, so the
	// answer is the same before and after a Compact.
	where := `bucket >= ` + micro(from) + ` AND bucket < ` + micro(to)
	var args []any
	if q.Exporter.IsValid() {
		where += ` AND exporter = ?`
		args = append(args, q.Exporter.String())
	}
	if q.LocalHosts != nil {
		if len(q.LocalHosts) == 0 {
			where += ` AND 0`
		} else {
			where += ` AND local_host IN (?)`
			args = append(args, q.LocalHosts)
		}
	}
	rs, err := s.read.Query(s.rctx(ctx), `SELECT registrable, sum(bytes_rx) AS rx, sum(bytes_tx) AS tx, sum(flows), uniqExact(local_host),
			uniqExactIf(local_mac, local_mac != ''), sum(rx + tx) OVER (), countIf(registrable != '') OVER ()
		FROM `+tbl+` WHERE `+where+` GROUP BY registrable ORDER BY rx + tx DESC, registrable LIMIT ?`, append(args, uint64(q.Limit))...)
	if err != nil {
		return res, err
	}
	defer rs.Close()
	for rs.Next() {
		var it flowdata.DomainItem
		var hosts, devices, count uint64
		var total float64
		if err := rs.Scan(&it.Registrable, &it.ReceivedBytes, &it.SentBytes, &it.Flows, &hosts, &devices, &total, &count); err != nil {
			return res, err
		}
		it.LocalHosts, it.Devices = int(hosts), int(devices)
		it.TotalBytes = it.ReceivedBytes + it.SentBytes
		res.Items = append(res.Items, it)
		res.TotalBytes, res.Count = total, int(count)
	}
	return res, rs.Err()
}

// fillLimit is how long one FillDomains call may take, so that one stuck on a mutation
// can't hold the loop that runs it (it also builds the Domain Rollups) for good.
const fillLimit = 50 * time.Second

// fillTable is this instance's scratch table of names for FillDomains.
func (s *Store) fillTable() string { return s.qual(s.fillName()) }

func (s *Store) fillName() string { return "stg_" + s.own.Instance() + "_fill" }

// FillDomains gives a domain to raw Flows that ended at or after since and have none:
// those stored before the DNS lookup that names them was collected. name returns the name
// for a Flow's Local Host, Remote IP and start, or "". It returns how many Flows got one.
//
// Raw Flows have no row id, so a Flow is found by what it holds. The Flows without a
// domain are grouped by (Local Host, Remote IP, start), the groups are named, and the
// names are written back with one mutation that looks them up in a scratch Join table.
// The mutation rewrites only the domain column of the parts it touches (domain is not in
// the sorting key). ADR 0010 records why.
func (s *Store) FillDomains(ctx context.Context, since time.Time, name func(local, remote netip.Addr, start time.Time) string) (int, error) {
	if err := s.owned(); err != nil {
		return 0, err
	}
	// Calls share one scratch table and kill each other's mutation, so they run one at a time.
	s.fillMu.Lock()
	defer s.fillMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, fillLimit)
	defer cancel()
	unnamed := fmt.Sprintf(`domain = '' AND end_ts >= %s AND direction IN (%d, %d) AND local_host IS NOT NULL AND peer IS NOT NULL`,
		micro(since), flow.DirectionInbound, flow.DirectionOutbound)
	rows, err := s.write.Query(bulk(ctx), `SELECT assumeNotNull(local_host), assumeNotNull(peer), start_ts, count() FROM `+s.qual("flows")+`
		WHERE `+unnamed+` GROUP BY local_host, peer, start_ts`)
	if err != nil {
		return 0, err
	}
	type fill struct {
		local, peer string
		start       time.Time
		name        string
	}
	var fills []fill
	filled := 0
	for rows.Next() {
		var f fill
		var n uint64
		if err := rows.Scan(&f.local, &f.peer, &f.start, &n); err != nil {
			rows.Close()
			return 0, err
		}
		l, err1 := netip.ParseAddr(f.local)
		p, err2 := netip.ParseAddr(f.peer)
		if err1 != nil || err2 != nil {
			continue
		}
		if f.name = name(l, p, f.start.UTC()); f.name != "" {
			fills = append(fills, f)
			filled += int(n)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(fills) == 0 {
		return 0, err
	}

	// The days a mutation touches are held shared, like a write, so that a ReplaceDay
	// can't swap one in while the mutation runs and lose it.
	days := map[string]bool{}
	for d := dayStart(since); !d.After(time.Now().UTC().Add(24 * time.Hour)); d = d.Add(24 * time.Hour) {
		days[partitionID(d)] = true
	}
	unlock, err := s.lockShared(ctx, ids("flows", days))
	if err != nil {
		return 0, err
	}
	defer unlock()

	stg := s.fillTable()
	if err := s.write.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+stg+` (local_host String, peer String, start_ts `+dt+`, name String)
		ENGINE = Join(ANY, LEFT, local_host, peer, start_ts)`); err != nil {
		return 0, fmt.Errorf("staging domains: %w", err)
	}
	// A mutation that was left running by an earlier call that failed would read the table
	// as it is filled now.
	if err := s.killFillMutations(ctx); err != nil {
		return 0, err
	}
	if err := s.write.Exec(ctx, `TRUNCATE TABLE `+stg); err != nil {
		return 0, fmt.Errorf("staging domains: %w", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = s.write.Exec(cctx, `TRUNCATE TABLE IF EXISTS `+stg)
	}()
	b, err := s.write.PrepareBatch(ctx, `INSERT INTO `+stg+` (local_host, peer, start_ts, name)`)
	if err != nil {
		return 0, err
	}
	for _, f := range fills {
		if err := b.Append(f.local, f.peer, f.start, f.name); err != nil {
			_ = b.Abort()
			return 0, err
		}
	}
	if err := b.Send(); err != nil {
		return 0, err
	}
	get := `joinGet('` + s.db + `.` + s.fillName() + `', 'name', assumeNotNull(local_host), assumeNotNull(peer), start_ts)`
	// mutations_sync = 2 returns when the mutation is done, so the scratch table is not
	// needed after the call. max_execution_time does not limit that wait, and a mutation
	// stuck behind a failing one never ends, so ctx's deadline (fillLimit) does.
	err = s.write.Exec(ch.Context(ctx, ch.WithSettings(ch.Settings{"mutations_sync": 2})),
		`ALTER TABLE `+s.qual("flows")+` UPDATE domain = `+get+` WHERE `+unnamed+` AND `+get+` != ''`)
	if err != nil {
		// The mutation may still be queued: end it before its table goes.
		kctx, kcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer kcancel()
		_ = s.killFillMutations(kctx)
		return 0, fmt.Errorf("filling domains: %w", err)
	}
	for id := range days {
		s.arrivals.Filled(dayKey{"flows", id}, since, name)
	}
	return filled, nil
}

// killFillMutations ends the unfinished fill mutations of flows, whichever instance
// started them. The owner row makes this Flowmon the only writer of the database, so every
// one of them is stale or its own. A fill mutation whose scratch table is gone fails for
// good and holds every later mutation of its parts behind it.
func (s *Store) killFillMutations(ctx context.Context) error {
	return s.write.Exec(ctx, `KILL MUTATION WHERE database = ? AND table = 'flows' AND match(command, 'stg_[0-9a-f]+_fill') SYNC`, s.db)
}
