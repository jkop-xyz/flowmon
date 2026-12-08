package flowdata

import "context"

// Set is a kind of Flow Data that has no day: a small collection that describes the whole
// store. A move between engines copies every Set after every Table, with the operations of
// Sets, so nothing Flow Data keeps is left behind.
//
// Retention and the disk cap never touch a Set. First-seen records are the history that
// says what is news (dropping them would fire first-seen Events again for old traffic),
// ASN Owner names are one row per ASN, and markers are single values.
type Set string

// Sets.
const (
	// SetASNOwners is the name of each ASN Owner, as the latest Flow gave it.
	SetASNOwners Set = "asn_owners"
	// SetFirstSeen is when each Device first did each thing (ADR 0006).
	SetFirstSeen Set = "first_seen"
	// SetMarkers is the progress an engine keeps about its own data, such as how far Domain
	// Rollups are built (DomainRollupsBuilt). Each row is a key and its value.
	SetMarkers Set = "markers"
)

// AllSets lists every Set.
var AllSets = []Set{SetASNOwners, SetFirstSeen, SetMarkers}

// SetColumns names the columns of a Set's rows, in order. The Go values are as for Row.
func SetColumns(s Set) []string { return setColumns[s] }

var setColumns = map[Set][]string{
	SetASNOwners: {"asn", "name", "updated"},
	SetFirstSeen: {"mac", "dimension", "value", "first_seen", "last_seen"},
	SetMarkers:   {"key", "value"},
}

// Sets is what an engine offers per Set. Like the day operations, moving data between
// engines needs only these.
type Sets interface {
	// CountSet counts the rows ExportSet gives.
	CountSet(ctx context.Context, s Set) (int64, error)
	// ExportSet streams every row of s.
	ExportSet(ctx context.Context, s Set, yield func([]Row) error) error
	// ImportSet merges rows into s, and importing the same rows again changes nothing. A
	// row the engine already has is kept unless the imported one carries more: an ASN
	// Owner name with a later update time wins, first-seen records keep the earliest first
	// and the latest last time, and a marker the engine already has is kept (its own
	// builds have moved it).
	ImportSet(ctx context.Context, s Set, rows Rows) error
}
