package clickhouse

import (
	"context"
	"sort"

	"golang.org/x/sync/semaphore"
)

// A day of a table is replaced as a whole: REPLACE PARTITION swaps in what the staging
// table holds, so anything inserted into the day after the stream began reading it would
// be thrown away. Ingest and the operations that replace or drop a day therefore share a
// lock per (table, day). Writes hold the days they touch shared, so they never wait for
// each other; a ReplaceDay, a DropDay, or a build that swaps a partition holds its day
// exclusively across the stream and the swap. RewriteDay, for a day that is being written
// to, holds it only at the start and the end. Ingest into other days goes on meanwhile.
// The lock order is rewriteMu, domainMu, the sorted order of the keys, then stageMu.
//
// The lock is a weighted semaphore, which a context can cancel: ingest stops waiting when
// Flowmon stops.

// turn is a mutex whose wait a context can end, for the same reason: what holds one may
// wait on the server for a long time.
type turn struct{ s *semaphore.Weighted }

func newTurn() turn { return turn{semaphore.NewWeighted(1)} }

func (t turn) take(ctx context.Context) (done func(), err error) {
	if err := t.s.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	return func() { t.s.Release(1) }, nil
}

type dayKey struct{ table, id string }

// exclusive is the weight of an exclusive hold: more than any number of shared ones.
const exclusive = 1 << 30

func (s *Store) dayLock(k dayKey) *semaphore.Weighted {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.dayLocks[k]
	if l == nil {
		l = semaphore.NewWeighted(exclusive)
		s.dayLocks[k] = l
	}
	return l
}

func sortedKeys(keys []dayKey) []dayKey {
	seen := map[dayKey]bool{}
	var uniq []dayKey
	for _, k := range keys {
		if !seen[k] {
			seen[k] = true
			uniq = append(uniq, k)
		}
	}
	sort.Slice(uniq, func(i, j int) bool {
		if uniq[i].table != uniq[j].table {
			return uniq[i].table < uniq[j].table
		}
		return uniq[i].id < uniq[j].id
	})
	return uniq
}

// acquire holds every key with weight n until the returned function is called, once no swap
// of theirs is under way on the server. It gives up, holding nothing, when ctx ends first.
func (s *Store) acquire(ctx context.Context, keys []dayKey, n int64) (unlock func(), err error) {
	uniq := sortedKeys(keys)
	var held []*semaphore.Weighted
	release := func() {
		for _, l := range held {
			l.Release(n)
		}
	}
	for _, k := range uniq {
		l := s.dayLock(k)
		if err := l.Acquire(ctx, n); err != nil {
			release()
			return nil, err
		}
		held = append(held, l)
	}
	for _, k := range uniq {
		if err := s.settle(ctx, k); err != nil {
			release()
			return nil, err
		}
	}
	return release, nil
}

// lockShared holds the days shared.
func (s *Store) lockShared(ctx context.Context, keys []dayKey) (func(), error) {
	return s.acquire(ctx, keys, 1)
}

// lockDays holds the days exclusively.
func (s *Store) lockDays(ctx context.Context, keys ...dayKey) (func(), error) {
	return s.acquire(ctx, keys, exclusive)
}

func ids(table string, days map[string]bool) []dayKey {
	var out []dayKey
	for id := range days {
		out = append(out, dayKey{table, id})
	}
	return out
}
