// Package interfaces keeps each Exporter's Interfaces: interface number → name mappings
// with the time range each was valid, and Interface Roles (ADR 0003). Interfaces are
// identified by name, because numbers can change after a reconnect or reboot. An
// Interface that has no name yet holds its role by number until it gets one, and the
// role moves onto the name then.
//
// A name the user gives an Interface takes its role along, and Flows from before the rename
// are classified the same way. Which Interface a number stood for at a time is worked out
// from the mapping history (identity.go), and every question about a role goes through it.
package interfaces

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"sort"
	"strings"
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

func (r Role) label() string {
	switch r {
	case RoleWAN:
		return "WAN"
	case RoleLAN:
		return "LAN"
	case RoleTunnel:
		return "Tunnel"
	}
	return "no role"
}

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
	// RestoreInterfaceRoles is SetInterfaceRoles that also records a classification change, if
	// the Exporter classifies by interface.
	RestoreInterfaceRoles(ctx context.Context, exporter netip.Addr, byName map[string]string, byIndex map[uint32]string, at time.Time, description string) error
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

	// writeMu orders the writers of names and roles, so a store write can run without holding
	// mu, which the classifier's reads wait on. Take it before mu.
	writeMu sync.Mutex

	mu       sync.RWMutex
	mappings map[netip.Addr]map[uint32][]mapping // oldest first
	ids      map[netip.Addr]identities           // from mappings
	roles    map[netip.Addr]map[string]Role
	// indexRoles are the roles of numbers with no name, or with only the name the user gave
	// an Interface that has another number now.
	indexRoles map[netip.Addr]map[uint32]Role
	// unsaved is the Exporters whose roles moved to another name and aren't stored that way yet.
	unsaved map[netip.Addr]bool
	changes map[netip.Addr][]Change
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
	r := &Registry{store: store, mappings: map[netip.Addr]map[uint32][]mapping{}, ids: map[netip.Addr]identities{}, roles: map[netip.Addr]map[string]Role{},
		indexRoles: map[netip.Addr]map[uint32]Role{}, unsaved: map[netip.Addr]bool{}, changes: map[netip.Addr][]Change{}, reported: map[reportKey]string{}}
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
	// A write that failed in an earlier run, or a version that didn't take roles along, left a
	// role on a number that has a name by now, or on a past name.
	for exp := range r.mappings {
		renamed := r.settleLocked(exp)
		if len(renamed) == 0 {
			if err := r.saveRoles(ctx, exp); err != nil {
				return nil, err
			}
			continue
		}
		parts := make([]string, len(renamed))
		for i, name := range renamed {
			parts[i] = fmt.Sprintf("%s is %s", name, r.roles[exp][name].label())
		}
		names, indexes := stored(r.roles[exp], r.indexRoles[exp])
		if err := store.RestoreInterfaceRoles(ctx, exp, names, indexes, time.Now(), "interface roles kept through a rename: "+strings.Join(parts, ", ")); err != nil {
			return nil, err
		}
		delete(r.unsaved, exp)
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
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	// An earlier write of the roles may have failed. The stored roles must fit the names they
	// have now before a name can go to another Interface.
	if err := r.saveRoles(ctx, exporter); err != nil {
		return false, err
	}
	r.mu.Lock()
	cur, ok := current(r.mappings[exporter][index])
	switch {
	case ok && cur.name == name:
		r.mu.Unlock()
		return false, nil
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
	hist := slices.Clone(r.mappings[exporter][index])
	r.mu.Unlock()

	// Two names given in the same instant would have no order.
	now = now.UTC().Truncate(time.Microsecond)
	if ok && !now.After(cur.from) {
		now = cur.from.Add(time.Microsecond)
	}
	for source == SourceUser && startsAt(r.mappings[exporter], now) {
		now = now.Add(time.Microsecond)
	}
	if ok {
		hist[len(hist)-1].to = now
	}
	hist = append(hist, mapping{name: name, source: source, from: now})
	mappings := maps.Clone(r.mappings[exporter])
	if mappings == nil {
		mappings = map[uint32][]mapping{}
	}
	mappings[index] = hist
	ids := identify(mappings)

	// A renamed Interface takes its own role along, not one left on the name by an Interface
	// that has no number any more.
	if left := r.ids[exporter].byName[name]; ok && source == SourceUser && left != nil && ids.now(index) == ids.at(index, now.Add(-1)) && r.roles[exporter][name] != "" {
		byName := maps.Clone(r.roles[exporter])
		delete(byName, name)
		if err := r.storeRoles(ctx, exporter, byName, r.indexRoles[exporter]); err != nil {
			return false, err
		}
	}
	if r.store != nil {
		if err := r.store.ReplaceMapping(ctx, flowstore.MappingRecord{Exporter: exporter, Index: index, Name: name, Source: source, ValidFrom: now}); err != nil {
			return false, err
		}
	}
	r.mu.Lock()
	r.mappings[exporter] = mappings
	r.settleLocked(exporter)
	// The user's own rename is no news to them: only the Exporter's or SNMP's is recorded.
	if ok && source != SourceUser {
		r.recordLocked(exporter, Change{Index: index, OldName: cur.name, NewName: name, Source: source, At: now})
	}
	r.mu.Unlock()
	return true, r.saveRoles(ctx, exporter)
}

// settleLocked works out an Exporter's Interfaces from its mappings and puts their roles
// where they belong. It returns the names that took the role of a past name. Callers hold
// r.mu, or are Load.
func (r *Registry) settleLocked(exporter netip.Addr) []string {
	ids := identify(r.mappings[exporter])
	names, indexes, renamed := ids.settle(r.roles[exporter], r.indexRoles[exporter])
	if !maps.Equal(names, r.roles[exporter]) || !maps.Equal(indexes, r.indexRoles[exporter]) {
		r.unsaved[exporter] = true
	}
	r.ids[exporter], r.roles[exporter], r.indexRoles[exporter] = ids, names, indexes
	return renamed
}

// startsAt says whether a number got its name at t.
func startsAt(mappings map[uint32][]mapping, t time.Time) bool {
	for _, hist := range mappings {
		if hist[len(hist)-1].from.Equal(t) {
			return true
		}
	}
	return false
}

// saveRoles stores an Exporter's roles if they moved to other names since they were stored.
// Callers hold writeMu and not mu, or are Load.
func (r *Registry) saveRoles(ctx context.Context, exporter netip.Addr) error {
	if !r.unsaved[exporter] {
		return nil
	}
	return r.storeRoles(ctx, exporter, r.roles[exporter], r.indexRoles[exporter])
}

// stored is roles as the store takes them.
func stored(byName map[string]Role, byIndex map[uint32]Role) (map[string]string, map[uint32]string) {
	names, indexes := map[string]string{}, map[uint32]string{}
	for name, role := range byName {
		names[name] = string(role)
	}
	for index, role := range byIndex {
		indexes[index] = string(role)
	}
	return names, indexes
}

// storeRoles persists an Exporter's roles, then replaces them in memory. Callers hold
// writeMu and not mu: the store write doesn't hold up readers.
func (r *Registry) storeRoles(ctx context.Context, exporter netip.Addr, byName map[string]Role, byIndex map[uint32]Role) error {
	if r.store != nil {
		names, indexes := stored(byName, byIndex)
		if err := r.store.SetInterfaceRoles(ctx, exporter, names, indexes); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roles[exporter], r.indexRoles[exporter] = byName, byIndex
	delete(r.unsaved, exporter)
	return nil
}

// roleLocked is the role of an interface number that stands for id: the one under the
// Interface's name, or the number's own if it stands for no known one. Callers hold r.mu.
func (r *Registry) roleLocked(exporter netip.Addr, index uint32, id *identity) Role {
	if id != nil {
		return r.roles[exporter][id.name()]
	}
	return r.indexRoles[exporter][index]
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

// WAN returns an Exporter's WAN Interfaces, each once and under the number it has now: after
// a renumber the old number can still have the name, if nothing took it.
func (r *Registry) WAN(exporter netip.Addr) []Interface {
	r.mu.RLock()
	defer r.mu.RUnlock()
	exporter = exporter.Unmap()
	ids := r.ids[exporter]
	since := map[*identity]time.Time{}
	newest := map[*identity]uint32{}
	namedAt := map[string]time.Time{} // when a number last got a name from SNMP or an Options Template
	indexes := slices.Sorted(maps.Keys(r.mappings[exporter]))
	for _, index := range indexes {
		if id, spans := ids.now(index), ids.spans[index]; id != nil && !spans[len(spans)-1].from.Before(since[id]) {
			newest[id], since[id] = index, spans[len(spans)-1].from
		}
		if m := reported(r.mappings[exporter][index]); m.source != SourceUser && m.from.After(namedAt[m.name]) {
			namedAt[m.name] = m.from
		}
	}
	var out []Interface
	for _, index := range indexes {
		hist := r.mappings[exporter][index]
		m, ok := current(hist)
		id := ids.now(index)
		if !ok || r.roleLocked(exporter, index, id) != RoleWAN || id != nil && newest[id] != index {
			continue
		}
		i := Interface{Index: index, Name: m.name, Source: m.source, Role: RoleWAN}
		if rep := reported(hist); rep.source != SourceUser && !rep.from.Before(namedAt[rep.name]) {
			i.Reported = rep.name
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
			out = append(out, Interface{Index: idx, Name: m.name, Source: m.source, Role: r.roleLocked(exporter, idx, r.ids[exporter].now(idx))})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

// RoleOf is the role of an interface number now: its name's role, or the role it holds
// by number while it has no name of its own.
func (r *Registry) RoleOf(exporter netip.Addr, index uint32) Role {
	r.mu.RLock()
	defer r.mu.RUnlock()
	exporter = exporter.Unmap()
	return r.roleLocked(exporter, index, r.ids[exporter].now(index))
}

// Roles returns an Exporter's roles by interface name, for describing a change. An
// Interface with no name of its own is listed as "interface N", and past names are left out.
func (r *Registry) Roles(exporter netip.Addr) map[string]Role {
	r.mu.RLock()
	defer r.mu.RUnlock()
	exporter = exporter.Unmap()
	out := maps.Clone(r.roles[exporter])
	if out == nil {
		out = map[string]Role{}
	}
	for index, role := range r.indexRoles[exporter] {
		out[fmt.Sprintf("interface %d", index)] = role
	}
	return out
}

// ErrBadRole is returned for an unknown role.
var ErrBadRole = errors.New("interfaces: role must be wan, lan or tunnel")

// SetRoles replaces an Exporter's Interface Roles. An Interface not listed has no role, unless
// it has no number now: it isn't on the page, and Reprocess still needs the role it had.
// byName keys are interface names. byIndex keys are interface numbers: the role goes on the
// name of the number's Interface, or stays on the number while it has none.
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
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	ids := r.ids[exporter]
	for index, name := range ids.alone {
		if role, listed := names[name]; listed && ids.byName[name] == nil {
			indexes[index] = role
			delete(names, name)
		}
	}
	for index, role := range byIndex {
		if ok, _ := valid(role); !ok || index == 0 {
			continue
		}
		if id := ids.now(index); id != nil {
			names[id.name()] = role
		} else {
			indexes[index] = role
		}
	}
	for name, id := range ids.byName {
		if _, listed := byName[name]; !listed && id.numbers == 0 && r.roles[exporter][name] != "" {
			names[name] = r.roles[exporter][name]
		}
	}
	names, indexes, _ = ids.settle(names, indexes)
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
	r.mu.RLock()
	role := r.roleLocked(exporter, index, r.ids[exporter].at(index, at))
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
