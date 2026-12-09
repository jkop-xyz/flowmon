package clickhouse

import (
	"sort"
	"sync"
)

// A day of a table is replaced as a whole: REPLACE PARTITION swaps in what the staging
// table holds, so anything inserted into the day after the stream began reading it would
// be thrown away. Ingest and the replacing operations therefore share a lock per (table,
// day). Writes hold the days they touch shared, so they never wait for each other; a
// ReplaceDay, or a build that swaps a partition, holds its day exclusively across the
// stream and the swap. Ingest into other days goes on meanwhile. The lock order is the
// sorted order of the keys, then stageMu.

type dayKey struct{ table, id string }

func (s *Store) dayLock(k dayKey) *sync.RWMutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.dayLocks[k]
	if l == nil {
		l = &sync.RWMutex{}
		s.dayLocks[k] = l
	}
	return l
}

// lockShared holds every key shared until the returned function is called.
func (s *Store) lockShared(keys []dayKey) (unlock func()) {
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
	locks := make([]*sync.RWMutex, len(uniq))
	for i, k := range uniq {
		locks[i] = s.dayLock(k)
		locks[i].RLock()
	}
	return func() {
		for _, l := range locks {
			l.RUnlock()
		}
	}
}

// lockDay holds one day of a table exclusively until the returned function is called.
func (s *Store) lockDay(k dayKey) (unlock func()) {
	l := s.dayLock(k)
	l.Lock()
	return l.Unlock
}

func ids(table string, days map[string]bool) []dayKey {
	var out []dayKey
	for id := range days {
		out = append(out, dayKey{table, id})
	}
	return out
}
