package flowdata

import "time"

// KeepLimits makes a copy keep only mem rows in memory and disk bytes in its file, and
// replay in rounds until tail rows are left.
func KeepLimits(mem int, disk int64, tail int) (restore func()) {
	m, d, t := maxKept, maxSpill, tailRows
	maxKept, maxSpill, tailRows = mem, disk, tail
	return func() { maxKept, maxSpill, tailRows = m, d, t }
}

// OutpacedAfter makes a move say that the new engine is too slow after d.
func OutpacedAfter(d time.Duration) (restore func()) {
	old := outpacedAfter
	outpacedAfter = d
	return func() { outpacedAfter = old }
}
