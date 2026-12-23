package interfaces

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// identity is one Interface through its names and numbers. Its role is stored under its
// name.
type identity struct {
	name  string    // the one it has, or had when its last number went
	was   string    // the name before it
	since time.Time // when it got name
	// renamed is the names it had when the user gave it another, oldest first (restore).
	renamed []string
	numbers int // how many interface numbers stand for it now
	// handedOver is set when the user gave its last number a name another Interface had: they
	// are moving names between numbers, and this one waits for its new number.
	handedOver bool
}

// span is the Interface a number stands for from a time on. A nil one is a number that
// kept the name the user gave it while its Interface went to another number: it isn't
// known which Interface it is, so a role set on it stays on the number.
type span struct {
	from time.Time
	id   *identity
}

// identities says which Interface each number of an Exporter stood for, and when. It is
// worked out from the mapping history alone, so a restart gives the same answer.
type identities struct {
	spans map[uint32][]span // oldest first
	// byName is the Interfaces by the name each has. past is those that had a name no
	// Interface has now; the last to have it counts.
	byName, past map[string]*identity
	// alone is the names of the numbers that stand for no known Interface.
	alone map[uint32]string
}

// now is the Interface a number stands for, or nil if it has no name or lost its Interface.
func (ids identities) now(index uint32) *identity {
	if s := ids.spans[index]; len(s) > 0 {
		return s[len(s)-1].id
	}
	return nil
}

// at is now for a time in the past. Before a number's first name, that name is the best guess.
func (ids identities) at(index uint32, t time.Time) *identity {
	s := ids.spans[index]
	for i := len(s) - 1; i >= 0; i-- {
		if i == 0 || !t.Before(s[i].from) {
			return s[i].id
		}
	}
	return nil
}

func (ids identities) rename(id *identity, name, source string, at time.Time) {
	if id.name == name {
		return
	}
	if ids.byName[id.name] == id {
		delete(ids.byName, id.name)
		ids.past[id.name] = id
	}
	if id.name != "" && source == SourceUser {
		id.renamed = append(id.renamed, id.name)
	}
	id.was, id.name, id.since = id.name, name, at
	ids.byName[name] = id
	delete(ids.past, name)
}

// number is what replaying the history knows of an interface number.
type number struct {
	name     string
	reported bool // SNMP or an Options Template gave it name, not the user
	since    time.Time
	id       *identity
	// last is how SNMP or an Options Template last named it, and lastID the Interface it was
	// then. lostTo is that Interface once another number was reported by the name.
	last           mapping
	lastID, lostTo *identity
}

// identify replays an Exporter's mapping history.
//
// A number SNMP or an Options Template reports by a name is the Interface of that name. If
// it was a number reported by that name before, and the user named that one since, it moves
// to the newer number under the reported name, and the older number keeps only the user's
// name, even when that is the same one.
//
// A name the user gives a number renames its Interface. Only when another number has the
// name, or the number shares its old one, are they moving names between numbers: then each
// Interface stays with its name.
func identify(mappings map[uint32][]mapping) identities {
	type start struct {
		index uint32
		mapping
	}
	var starts []start
	for index, hist := range mappings {
		for _, m := range hist {
			starts = append(starts, start{index, m})
		}
	}
	slices.SortStableFunc(starts, func(a, b start) int {
		return cmp.Or(a.from.Compare(b.from), cmp.Compare(a.index, b.index))
	})

	ids := identities{spans: map[uint32][]span{}, byName: map[string]*identity{}, past: map[string]*identity{}, alone: map[uint32]string{}}
	numbers := map[uint32]*number{}
	index := map[*number]uint32{}
	stand := func(n *number, id *identity, from time.Time) {
		if n.id == id && len(ids.spans[index[n]]) > 0 {
			return
		}
		if n.id != nil {
			n.id.numbers--
		}
		if n.id = id; id != nil {
			id.numbers++
			id.handedOver = false
		}
		ids.spans[index[n]] = append(ids.spans[index[n]], span{from, id})
	}
	// outlived is the other numbers of n's Interface, if they are what a renumber left
	// behind: reported by its name, before n was.
	outlived := func(n *number) (old []*number, ok bool) {
		if n.id.numbers == 1 {
			return nil, true
		}
		for _, i := range slices.Sorted(maps.Keys(numbers)) {
			if o := numbers[i]; o != n && o.id == n.id {
				if !n.reported || !o.reported || !o.since.Before(n.since) {
					return nil, false
				}
				old = append(old, o)
			}
		}
		return old, true
	}
	// before is the number that was reported by a name before n is, if the user named it since
	// and it still stands for the Interface of that name.
	before := func(n *number, name string) (last *number) {
		by := ids.byName[name]
		for _, i := range slices.Sorted(maps.Keys(numbers)) {
			o := numbers[i]
			if o == n || o.last.name != name || o.reported || o.id == nil {
				continue
			}
			// If the user's name is another one, the number must be the Interface it was then, and
			// the only one of it, and no other Interface may have the name.
			if o.id != by && (o.id != o.lastID || o.id.numbers > 1 || by != nil && by.numbers > 0) {
				continue
			}
			if last == nil || o.last.from.After(last.last.from) {
				last = o
			}
		}
		return last
	}

	for _, s := range starts {
		n := numbers[s.index]
		if n == nil {
			n = &number{}
			numbers[s.index], index[n] = n, s.index
		}
		prev, id := n.id, ids.byName[s.name]
		held := id != nil && id.numbers > 0
		if s.source == SourceUser {
			if prev != nil && !held && (id == nil || !id.handedOver) {
				if old, ok := outlived(n); ok {
					for _, o := range old {
						stand(o, nil, s.from)
					}
					id = prev
				}
			}
		} else if o := before(n, s.name); o != nil {
			id, o.lostTo = o.id, o.id
			stand(o, nil, s.from)
		} else if id != nil {
			id.renamed = nil // only the name says that it is this one, not what it was called before
		}
		if id == nil {
			id = &identity{}
		}
		ids.rename(id, s.name, s.source, s.from)
		n.name, n.reported, n.since, n.lostTo = s.name, s.source != SourceUser, s.from, nil
		stand(n, id, s.from)
		if n.reported {
			n.last, n.lastID = s.mapping, id
		}
		if prev == nil || prev == id || prev.numbers > 0 {
			continue
		}
		// If it had taken this Interface from a number the user named, that is the one place
		// left for it, when the router gave n to another one, or when the two share the name.
		prev.handedOver = !n.reported
		var back *number
		shared := false
		for _, i := range slices.Sorted(maps.Keys(numbers)) {
			o, by := numbers[i], ids.byName[numbers[i].name]
			if back == nil && o.lostTo == prev && (by == prev || by == nil && n.reported) {
				back = o
			}
			shared = shared || o.id == nil && by == prev
		}
		if back != nil {
			ids.rename(prev, back.name, SourceUser, s.from)
			stand(back, prev, s.from)
			back.lostTo = nil
		} else if shared {
			// The name is that number's alone now, and so is a role under it.
			delete(ids.byName, prev.name)
			ids.past[prev.name] = prev
		}
	}
	for i, n := range numbers {
		if n.id == nil {
			ids.alone[i] = n.name
		}
	}
	return ids
}

// carry takes the role of each Interface that got its name at t along from the name before,
// and drops the roles of past names. old is the Interfaces before that: a role that another
// one left on the name is not taken.
func (ids identities) carry(byName map[string]Role, old identities, t time.Time) map[string]Role {
	out := maps.Clone(byName)
	if out == nil {
		out = map[string]Role{}
	}
	for name, id := range ids.byName {
		if id.was != "" && id.since.Equal(t) && old.byName[name] != nil {
			delete(out, name)
		}
	}
	ids.dropPast(out)
	for name, id := range ids.byName {
		if role := byName[id.was]; role != "" && id.since.Equal(t) {
			out[name] = role
		}
	}
	return out
}

// fold moves the role a number held onto the name of its Interface, once it stands for one.
// A name that has a role keeps it.
func (ids identities) fold(byName map[string]Role, byIndex map[uint32]Role) {
	for _, index := range slices.Sorted(maps.Keys(byIndex)) {
		if id := ids.now(index); id != nil {
			if byName[id.name] == "" {
				byName[id.name] = byIndex[index]
			}
			delete(byIndex, index)
		}
	}
}

// keep puts the role of a name on the numbers that have the name, but stand for no known
// Interface. It stays under the name too.
func (ids identities) keep(byName map[string]Role, byIndex map[uint32]Role) {
	for index, name := range ids.alone {
		if role := byName[name]; role != "" && ids.byName[name] == nil {
			byIndex[index] = role
		}
	}
}

// restore gives an Interface without a role the one on the last name the user took from it,
// and drops the roles of past names. It returns the names that got a role.
func (ids identities) restore(byName map[string]Role) (restored []string) {
	for _, name := range slices.Sorted(maps.Keys(ids.byName)) {
		id := ids.byName[name]
		for _, was := range slices.Backward(id.renamed) {
			if byName[name] == "" && ids.past[was] == id && byName[was] != "" {
				byName[name] = byName[was]
				restored = append(restored, name)
			}
		}
	}
	ids.dropPast(byName)
	return restored
}

func (ids identities) dropPast(byName map[string]Role) {
	maps.DeleteFunc(byName, func(name string, _ Role) bool { return ids.past[name] != nil })
}
