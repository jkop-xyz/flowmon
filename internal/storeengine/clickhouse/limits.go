package clickhouse

import "time"

// Kind is what a statement of a Patient does, which decides how long it may take. Every
// statement names its kind, so none has the longest limit by accident.
//
// The limits are for a server that is alive (Gone notices the others) and that keeps a
// statement waiting: a delete, for one, waits without an error while the disk has less free
// than the part it rewrites. A statement given up on may still run on the server, or run
// later, so what gives one up must be able to repeat it, and what waits for one must be able
// to wait this long.
type Kind int

const (
	// Export streams a day or a Set, for as long as what takes the rows needs.
	Export Kind = iota + 1
	// Count adds up or lists what a table holds. Whoever holds writes meanwhile sets a
	// deadline of its own (storemove.HoldLimit).
	Count
	// Build fills a table from another one, and makes or empties the table it fills.
	Build
	// Migration is a statement of a migration, which may rewrite the whole store.
	Migration
	// Swap swaps, drops or empties a day or a table. It moves no rows, and the server ends
	// one that waits for a lock (lock_acquire_timeout, 2 minutes). Flowmon gives up on it
	// last of all: until the server is done with it, nothing may write to that day (SwapRunning).
	Swap
	// Merge is an OPTIMIZE. Given up on, it is asked for again; nothing depends on it.
	Merge
	// Delete removes rows that are then written again. The server applies a delete only to
	// rows stored before it, so one that runs late, or twice, spares the new ones.
	Delete
	// Prune is retention's delete, which the disk budget waits for. The server goes on with
	// it by itself.
	Prune
	// Cleanup removes scratch tables and the like. What it leaves is removed at the next use
	// or the next start.
	Cleanup
)

// Limits is how long a statement of each Kind may take. A variable so tests can shorten it.
var Limits = map[Kind]time.Duration{
	Export:    longest,
	Count:     longest,
	Build:     longest,
	Migration: longest,
	Swap:      longest,
	Merge:     time.Hour,
	Delete:    10 * time.Minute,
	Prune:     time.Minute,
	Cleanup:   30 * time.Second,
}

const longest = 6 * time.Hour
