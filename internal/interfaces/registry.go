// Package interfaces keeps each Exporter's Interfaces: interface number → name mappings
// with the time range each was valid, and Interface Roles (ADR 0003). Interfaces are
// identified by name, because numbers can change after a reconnect or reboot. An
// Interface that has no name yet holds its role by number until it gets one, and the
// role moves onto the name then.
//
// A name the user gives an Interface takes its role along. The name it had before becomes a
// past name: it keeps the same role while no other Interface has it, so that Reprocess
// classifies the Flows from before the rename the same way.
package interfaces

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// Role is an Interface Role (GLOSSARY.md). The empty role means none is set.
type Role string

// Roles.
const (
	RoleWAN    Role = "wan"
	RoleLAN    Role = "lan"
	RoleTunnel Role = "tunnel"
)

// Name sources, from most to least trusted.
const (
	SourceUser    = "user"
	SourceSNMP    = "snmp"
	SourceOptions = "options"
)

func priority(source string) int {
	switch source {
	case SourceUser:
		return 3
	case SourceSNMP:
		return 2
	}
	return 1
}

// Persister stores mappings and roles. *flowstore.Store implements it.
type Persister interface {
	InterfaceMappings(ctx context.Context) ([]flowstore.MappingRecord, error)
	ReplaceMapping(ctx context.Context, m flowstore.MappingRecord) error
	InterfaceRoles(ctx context.Context) (map[netip.Addr]map[string]string, error)
	InterfaceIndexRoles(ctx context.Context) (map[netip.Addr]map[uint32]string, error)
	SetInterfaceRoles(ctx context.Context, exporter netip.Addr, byName map[string]string, byIndex map[uint32]string) error
}

type mapping struct {
	name     string
	source   string
	from, to time.Time // to is zero while current
}

// Change is a mapping change the Exporter or SNMP made, or a name one of them reported for an
// Interface the user named that differs from the last name the Exporter or SNMP gave it.
// Shown as a warning on the Exporter's page.
type Change struct {
	Index    uint32    `json:"index"`
	OldName  string    `json:"oldName"`
	NewName  string    `json:"newName"`
	Source   string    `json:"source"`
	At       time.Time `json:"at"`
	Conflict bool      `json:"conflict"`
}

// ChangeWindow is how long changes stay listed.
const ChangeWindow = 7 * 24 * time.Hour

// Registry is safe for concurrent use.
type Registry struct {
	store Persister

	// rolesMu orders the writers of roles, so the store write that persists them can run
	// without holding mu, which the classifier's reads wait on. Take it before mu.
	rolesMu sync.Mutex

	mu       sync.RWMutex
	mappings map[netip.Addr]map[uint32][]mapping // oldest first
	roles    map[netip.Addr]map[string]Role
	// indexRoles are the roles of Interfaces that have no name yet.
	indexRoles map[netip.Addr]map[uint32]Role
	changes    map[netip.Addr][]Change
	// reported is the name a source last reported for an Interface the user named, which it
	// can't replace: a conflict is news only when the reported name changes. It is not stored,
	// so after a restart the mapping history stands in for it.
	reported map[reportKey]string
}

type reportKey struct {
	exporter netip.Addr
	index    uint32
	source   string
}

// Load returns a Registry with the stored mappings and roles.
func Load(ctx context.Context, store Persister) (*Registry, error) {
	r := &Registry{store: store, mappings: map[netip.Addr]map[uint32][]mapping{}, roles: map[netip.Addr]map[string]Role{}, indexRoles: map[netip.Addr]map[uint32]Role{}, changes: map[netip.Addr][]Change{},
		reported: map[reportKey]string{}}
	if store == nil {
		return r, nil
	}
	ms, err := store.InterfaceMappings(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		if r.mappings[m.Exporter] == nil {
			r.mappings[m.Exporter] = map[uint32][]mapping{}
		}
		r.mappings[m.Exporter][m.Index] = append(r.mappings[m.Exporter][m.Index], mapping{name: m.Name, source: m.Source, from: m.ValidFrom, to: m.ValidTo})
	}
	roles, err := store.InterfaceRoles(ctx)
	if err != nil {
		return nil, err
	}
	for exp, byName := range roles {
		r.roles[exp] = map[string]Role{}
		for name, role := range byName {
			r.roles[exp][name] = Role(role)
		}
	}
	byIndex, err := store.InterfaceIndexRoles(ctx)
	if err != nil {
		return nil, err
	}
	for exp, roles := range byIndex {
		r.indexRoles[exp] = map[uint32]Role{}
		for index, role := range roles {
			r.indexRoles[exp][index] = Role(role)
		}
	}
	// A fold that failed in an earlier run left a role on a number that has a name by now, or
	// on a past name.
	for exp := range r.mappings {
		if err := r.foldRoles(ctx, exp); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func current(hist []mapping) (mapping, bool) {
	if len(hist) == 0 || !hist[len(hist)-1].to.IsZero() {
		return mapping{}, false
	}
	return hist[len(hist)-1], true
}

// ErrBadName is returned for an empty or overly long interface name.
var ErrBadName = errors.New("interfaces: name must be 1–64 characters")

// SetName maps an interface number to a name from a source. A name the user set is only
// replaced by the user; when SNMP or an Options Template reports a name for it other than
// the last one reported, that is recorded as a conflict instead. It reports whether the
// mapping changed.
func (r *Registry) SetName(ctx context.Context, exporter netip.Addr, index uint32, name, source string, now time.Time) (bool, error) {
	if name == "" || len([]rune(name)) > 64 {
		return false, ErrBadName
	}
	exporter = exporter.Unmap()
	r.mu.Lock()
	cur, ok := current(r.mappings[exporter][index])
	switch {
	case ok && cur.name == name:
		r.mu.Unlock()
		// Nothing changed, but an earlier fold of this Interface's role may have failed.
		return false, r.foldRoles(ctx, exporter)
	case ok && priority(source) < priority(cur.source):
		// The Exporter still saying what it said when the user renamed it is no news; a new
		// name from it is, such as another Interface taking the number.
		if r.lastReportedLocked(exporter, index, source) != name {
			r.recordLocked(exporter, Change{Index: index, OldName: cur.name, NewName: name, Source: source, At: now.UTC(), Conflict: true})
		}
		r.reported[reportKey{exporter, index, source}] = name
		r.mu.Unlock()
		return false, nil
	}
	r.mu.Unlock()

	if r.store != nil {
		if err := r.store.ReplaceMapping(ctx, flowstore.MappingRecord{Exporter: exporter, Index: index, Name: name, Source: source, ValidFrom: now}); err != nil {
			return false, err
		}
	}
	r.mu.Lock()
	if r.mappings[exporter] == nil {
		r.mappings[exporter] = map[uint32][]mapping{}
	}
	hist := r.mappings[exporter][index]
	if len(hist) > 0 && hist[len(hist)-1].to.IsZero() {
		hist[len(hist)-1].to = now.UTC()
	}
	role := r.roleLocked(exporter, index)
	r.mappings[exporter][index] = append(hist, mapping{name: name, source: source, from: now.UTC()})
	// The user's own rename is no news to them: only the Exporter's or SNMP's is recorded.
	if ok && source != SourceUser {
		r.recordLocked(exporter, Change{Index: index, OldName: cur.name, NewName: name, Source: source, At: now.UTC()})
	}
	r.mu.Unlock()
	if ok && source == SourceUser && role != "" {
		return true, r.moveRole(ctx, exporter, index, role)
	}
	return true, r.foldRoles(ctx, exporter)
}

// moveRole gives the name the user just gave an Interface the role the Interface had, even
// if it is a past name of another one that left a role on it. A name another Interface has
// now stays as it is.
func (r *Registry) moveRole(ctx context.Context, exporter netip.Addr, index uint32, role Role) error {
	r.rolesMu.Lock()
	defer r.rolesMu.Unlock()
	r.mu.RLock()
	m, ok := current(r.mappings[exporter][index])
	move := ok && r.roles[exporter][m.name] != role && !r.usedElsewhereLocked(exporter, index, m.name)
	byName, byIndex := maps.Clone(r.roles[exporter]), maps.Clone(r.indexRoles[exporter])
	r.mu.RUnlock()
	if !move {
		return nil
	}
	if byName == nil {
		byName = map[string]Role{}
	}
	byName[m.name] = role
	delete(byIndex, index)
	return r.storeRoles(ctx, exporter, byName, byIndex)
}

// usedElsewhereLocked says whether another number of the Exporter has this name now.
// Callers hold r.mu.
func (r *Registry) usedElsewhereLocked(exporter netip.Addr, index uint32, name string) bool {
	for other, hist := range r.mappings[exporter] {
		if m, ok := current(hist); ok && other != index && m.name == name {
			return true
		}
	}
	return false
}

// pastNamesLocked is the names an Interface had before the user renamed it to the one it has
// now, newest first, without those an Interface has today. A name that SNMP or an Options
// Template replaced isn't one: the number may have gone to another Interface then. Callers
// hold r.mu.
func (r *Registry) pastNamesLocked(exporter netip.Addr, index uint32) []mapping {
	hist := r.mappings[exporter][index]
	cur, ok := current(hist)
	var out []mapping
	for i := len(hist) - 1; ok && i > 0 && hist[i].source == SourceUser; i-- {
		if m := hist[i-1]; m.name != cur.name && !r.usedElsewhereLocked(exporter, index, m.name) {
			out = append(out, m)
		}
	}
	return out
}

// inheritedLocked is the role an Interface's name takes when it has none of its own: the
// one its number held before it had a name, or the one a past name has. Roles are stored
// that way too, by foldRoles; this answers for one whose write failed or hasn't run yet.
// Callers hold r.mu.
func (r *Registry) inheritedLocked(exporter netip.Addr, index uint32) Role {
	if role := r.indexRoles[exporter][index]; role != "" {
		return role
	}
	past := r.pastNamesLocked(exporter, index)
	if len(past) == 0 {
		return ""
	}
	if m, _ := current(r.mappings[exporter][index]); r.usedElsewhereLocked(exporter, index, m.name) {
		return ""
	}
	for _, m := range past {
		if role := r.roles[exporter][m.name]; role != "" {
			return role
		}
	}
	return ""
}

// foldRoles stores the role each name takes from its Interface: the one the Interface holds
// by number, once the number has a name, or the one of a past name. A name that already has
// a role of its own keeps it, and the number's role is dropped: the name is what stays with
// the Interface across renumbering. Nothing to fold is no write, and running it again
// changes nothing.
func (r *Registry) foldRoles(ctx context.Context, exporter netip.Addr) error {
	r.rolesMu.Lock()
	defer r.rolesMu.Unlock()
	r.mu.RLock()
	byName := maps.Clone(r.roles[exporter])
	byIndex := maps.Clone(r.indexRoles[exporter])
	changed := false
	for _, index := range slices.Sorted(maps.Keys(r.mappings[exporter])) {
		m, named := current(r.mappings[exporter][index])
		if !named {
			continue
		}
		if byName[m.name] == "" {
			if role := r.inheritedLocked(exporter, index); role != "" {
				if byName == nil {
					byName = map[string]Role{}
				}
				byName[m.name], changed = role, true
			}
		}
		if _, held := byIndex[index]; held {
			delete(byIndex, index)
			changed = true
		}
	}
	r.mu.RUnlock()
	if !changed {
		return nil
	}
	return r.storeRoles(ctx, exporter, byName, byIndex)
}

// storeRoles persists an Exporter's roles, then replaces them in memory. Callers hold
// rolesMu and not mu: the store write doesn't hold up readers.
func (r *Registry) storeRoles(ctx context.Context, exporter netip.Addr, byName map[string]Role, byIndex map[uint32]Role) error {
	if r.store != nil {
		names := map[string]string{}
		for name, role := range byName {
			names[name] = string(role)
		}
		indexes := map[uint32]string{}
		for index, role := range byIndex {
			indexes[index] = string(role)
		}
		if err := r.store.SetInterfaceRoles(ctx, exporter, names, indexes); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roles[exporter] = byName
	r.indexRoles[exporter] = byIndex
	return nil
}

// roleLocked is the role of an Interface: its name's, or the one it inherits while its name
// has none. Callers hold r.mu.
func (r *Registry) roleLocked(exporter netip.Addr, index uint32) Role {
	if m, ok := current(r.mappings[exporter][index]); ok {
		if role := r.roles[exporter][m.name]; role != "" {
			return role
		}
	}
	return r.inheritedLocked(exporter, index)
}

// lastReportedLocked is the name an Interface was last reported by: the one source reported
// since the user named it, or else the last name SNMP or an Options Template gave it in the
// mapping history. "" if neither, which no report matches. Callers hold r.mu.
func (r *Registry) lastReportedLocked(exporter netip.Addr, index uint32, source string) string {
	if name, ok := r.reported[reportKey{exporter, index, source}]; ok {
		return name
	}
	hist := r.mappings[exporter][index]
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].source != SourceUser {
			return hist[i].name
		}
	}
	return ""
}

func (r *Registry) recordLocked(exporter netip.Addr, c Change) {
	list := r.changes[exporter]
	if n := len(list); n > 0 && list[n-1].Index == c.Index && list[n-1].NewName == c.NewName && list[n-1].Conflict == c.Conflict {
		list[n-1].At = c.At // the same conflict reported again
		return
	}
	if len(list) >= 100 {
		list = list[1:]
	}
	r.changes[exporter] = append(list, c)
}

// NameAt returns the name of an interface number at time t.
func (r *Registry) NameAt(exporter netip.Addr, index uint32, t time.Time) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	hist := r.mappings[exporter.Unmap()][index]
	for i := len(hist) - 1; i >= 0; i-- {
		m := hist[i]
		if !t.Before(m.from) && (m.to.IsZero() || t.Before(m.to)) {
			return m.name, true
		}
	}
	// Before the first mapping, the earliest name is the best guess.
	if len(hist) > 0 && t.Before(hist[0].from) {
		return hist[0].name, true
	}
	return "", false
}

// Interface is an Exporter's current interface.
type Interface struct {
	Index  uint32 `json:"index"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Role   Role   `json:"role"`
	// Reported is the name SNMP or an Options Template gives the Interface, "" when that isn't
	// known. It differs from Name when the user named it.
	Reported string `json:"-"`
}

// SNMP picks, out of the interfaces of the SNMP source that polls i's Exporter, the ones
// that are i: those of the name it is reported by, else of its own name, else the one with
// its number. A name can match several numbers, which are those the Interface has had.
func (i Interface) SNMP(ifs []flowstore.SNMPInterface) []flowstore.SNMPInterface {
	pick := func(is func(flowstore.SNMPInterface) bool) (out []flowstore.SNMPInterface) {
		for _, s := range ifs {
			if is(s) {
				out = append(out, s)
			}
		}
		return out
	}
	for _, name := range []string{i.Reported, i.Name} {
		if out := pick(func(s flowstore.SNMPInterface) bool { return name != "" && s.Name == name }); len(out) > 0 {
			return out
		}
	}
	return pick(func(s flowstore.SNMPInterface) bool { return s.IfIndex == i.Index })
}

// reported is the mapping by which SNMP or an Options Template last named an Interface,
// before any name the user gave it. A name only the user gave stands in for it.
func reported(hist []mapping) mapping {
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].source != SourceUser {
			return hist[i]
		}
	}
	return hist[len(hist)-1]
}

// WAN returns an Exporter's WAN Interfaces, each once and under the number it has now.
//
// After a renumber two numbers can stand for one Interface: the old one, which nothing took
// or which keeps the name the user gave it, and the new one, which is reported by the same
// name. The new one is the Interface.
func (r *Registry) WAN(exporter netip.Addr) []Interface {
	r.mu.RLock()
	defer r.mu.RUnlock()
	exporter = exporter.Unmap()
	type holder struct {
		index uint32
		since time.Time
	}
	holders := map[string]holder{} // by reported name: the number that got it last
	indexes := slices.Sorted(maps.Keys(r.mappings[exporter]))
	for _, index := range indexes {
		hist := r.mappings[exporter][index]
		if _, ok := current(hist); !ok {
			continue
		}
		if m := reported(hist); !m.from.Before(holders[m.name].since) {
			holders[m.name] = holder{index, m.from}
		}
	}
	var out []Interface
	for _, index := range indexes {
		hist := r.mappings[exporter][index]
		m, ok := current(hist)
		if !ok || r.roleLocked(exporter, index) != RoleWAN {
			continue
		}
		i := Interface{Index: index, Name: m.name, Source: m.source, Role: RoleWAN}
		rep := reported(hist)
		switch h := holders[rep.name]; {
		case h.index == index:
			if rep.source != SourceUser {
				i.Reported = rep.name
			}
		case !h.since.Before(m.from) && r.roleLocked(exporter, h.index) == RoleWAN:
			continue
		}
		out = append(out, i)
	}
	return out
}

// Current returns an Exporter's current mappings, by interface number.
func (r *Registry) Current(exporter netip.Addr) []Interface {
	r.mu.RLock()
	defer r.mu.RUnlock()
	exporter = exporter.Unmap()
	var out []Interface
	for idx, hist := range r.mappings[exporter] {
		if m, ok := current(hist); ok {
			out = append(out, Interface{Index: idx, Name: m.name, Source: m.source, Role: r.roleLocked(exporter, idx)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

// RoleOf is the role of an interface number now: its name's role, or the role it holds
// by number while it has no name.
func (r *Registry) RoleOf(exporter netip.Addr, index uint32) Role {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.roleLocked(exporter.Unmap(), index)
}

// Roles returns an Exporter's roles by interface name, for describing a change. An
// Interface with no name is listed as "interface N", and past names are left out.
func (r *Registry) Roles(exporter netip.Addr) map[string]Role {
	r.mu.RLock()
	defer r.mu.RUnlock()
	exporter = exporter.Unmap()
	out := maps.Clone(r.roles[exporter])
	if out == nil {
		out = map[string]Role{}
	}
	for index := range r.mappings[exporter] {
		for _, m := range r.pastNamesLocked(exporter, index) {
			delete(out, m.name)
		}
	}
	for index, role := range r.indexRoles[exporter] {
		out[fmt.Sprintf("interface %d", index)] = role
	}
	return out
}

// ErrBadRole is returned for an unknown role.
var ErrBadRole = errors.New("interfaces: role must be wan, lan or tunnel")

// SetRoles replaces an Exporter's Interface Roles. Interfaces not listed have no role.
// byName keys are interface names. byIndex keys are interface numbers: the role goes on
// the number's current name, or stays on the number while it has none. An Interface's past
// names get its role too, unless byName lists them.
func (r *Registry) SetRoles(ctx context.Context, exporter netip.Addr, byName map[string]Role, byIndex map[uint32]Role) error {
	exporter = exporter.Unmap()
	valid := func(role Role) (bool, error) {
		switch role {
		case RoleWAN, RoleLAN, RoleTunnel:
			return true, nil
		case "":
			return false, nil
		}
		return false, ErrBadRole
	}
	names := map[string]Role{}
	for name, role := range byName {
		ok, err := valid(role)
		if err != nil {
			return err
		}
		if ok {
			names[name] = role
		}
	}
	indexes := map[uint32]Role{}
	for _, role := range byIndex {
		if _, err := valid(role); err != nil {
			return err
		}
	}
	r.rolesMu.Lock()
	defer r.rolesMu.Unlock()
	r.mu.RLock()
	for index, role := range byIndex {
		if ok, _ := valid(role); !ok || index == 0 {
			continue
		}
		if m, named := current(r.mappings[exporter][index]); named {
			names[m.name] = role
		} else {
			indexes[index] = role
		}
	}
	until := map[string]time.Time{} // two Interfaces had the same past name: the later one counts
	for _, index := range slices.Sorted(maps.Keys(r.mappings[exporter])) {
		m, _ := current(r.mappings[exporter][index])
		for _, past := range r.pastNamesLocked(exporter, index) {
			if _, listed := byName[past.name]; listed || past.to.Before(until[past.name]) {
				continue
			}
			until[past.name] = past.to
			delete(names, past.name)
			if role := names[m.name]; role != "" {
				names[past.name] = role
			}
		}
	}
	r.mu.RUnlock()
	return r.storeRoles(ctx, exporter, names, indexes)
}

// Changes returns mapping changes and conflicts from the last ChangeWindow.
func (r *Registry) Changes(exporter netip.Addr, now time.Time) []Change {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []Change{}
	for _, c := range r.changes[exporter.Unmap()] {
		if now.Sub(c.At) <= ChangeWindow {
			out = append(out, c)
		}
	}
	return out
}

// RoleAt is the classifier's view of an interface: interface 0 is the Exporter itself.
func (r *Registry) RoleAt(exporter netip.Addr, index uint32, at time.Time) classify.InterfaceRole {
	if index == 0 {
		return classify.IfSelf
	}
	exporter = exporter.Unmap()
	name, named := r.NameAt(exporter, index, at)
	r.mu.RLock()
	role := r.indexRoles[exporter][index]
	if named {
		role = r.roles[exporter][name]
		if cur, ok := current(r.mappings[exporter][index]); role == "" && ok && cur.name == name {
			role = r.inheritedLocked(exporter, index)
		}
	}
	r.mu.RUnlock()
	switch role {
	case RoleWAN:
		return classify.IfWAN
	case RoleLAN:
		return classify.IfLAN
	case RoleTunnel:
		return classify.IfTunnel
	}
	return classify.IfUnknown
}
