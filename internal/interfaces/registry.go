// Package interfaces keeps each Exporter's Interfaces: interface number → name mappings
// with the time range each was valid, and Interface Roles (ADR 0003). Interfaces are
// identified by name, because numbers can change after a reconnect or reboot. An
// Interface that has no name yet holds its role by number until it gets one, and the
// role moves onto the name then.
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
	// A fold that failed in an earlier run left a role on a number that has a name by now.
	for exp := range r.indexRoles {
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
	r.mappings[exporter][index] = append(hist, mapping{name: name, source: source, from: now.UTC()})
	// The user's own rename is no news to them: only the Exporter's or SNMP's is recorded.
	if ok && source != SourceUser {
		r.recordLocked(exporter, Change{Index: index, OldName: cur.name, NewName: name, Source: source, At: now.UTC()})
	}
	r.mu.Unlock()
	return true, r.foldRoles(ctx, exporter)
}

// foldRoles moves each role an Interface holds by number onto its name, once the number has
// one. A name that already has a role of its own keeps it, and the number's role is dropped:
// the name is what stays with the Interface across renumbering. Nothing to fold is no write,
// and running it again changes nothing.
func (r *Registry) foldRoles(ctx context.Context, exporter netip.Addr) error {
	r.rolesMu.Lock()
	defer r.rolesMu.Unlock()
	r.mu.RLock()
	byName := maps.Clone(r.roles[exporter])
	byIndex := maps.Clone(r.indexRoles[exporter])
	indexes := make([]uint32, 0, len(byIndex))
	for index := range byIndex {
		if _, named := current(r.mappings[exporter][index]); named {
			indexes = append(indexes, index)
		}
	}
	slices.Sort(indexes)
	for _, index := range indexes {
		m, _ := current(r.mappings[exporter][index])
		if byName == nil {
			byName = map[string]Role{}
		}
		if _, has := byName[m.name]; !has {
			byName[m.name] = byIndex[index]
		}
		delete(byIndex, index)
	}
	r.mu.RUnlock()
	if len(indexes) == 0 {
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

// roleLocked is the role of an Interface: its name's, or the one it holds by number while
// its name has none (a fold waiting to run). Callers hold r.mu.
func (r *Registry) roleLocked(exporter netip.Addr, index uint32) Role {
	if m, ok := current(r.mappings[exporter][index]); ok {
		if role := r.roles[exporter][m.name]; role != "" {
			return role
		}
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
// Interface with no name is listed as "interface N".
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

// SetRoles replaces an Exporter's Interface Roles. Interfaces not listed have no role.
// byName keys are interface names. byIndex keys are interface numbers: the role goes on
// the number's current name, or stays on the number while it has none.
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
	name, named := r.NameAt(exporter, index, at)
	r.mu.RLock()
	role := r.indexRoles[exporter.Unmap()][index]
	if named {
		role = r.roles[exporter.Unmap()][name]
		// Right after naming, before the fold has run, the name takes the role its number held.
		if cur, ok := current(r.mappings[exporter.Unmap()][index]); role == "" && ok && cur.name == name {
			role = r.indexRoles[exporter.Unmap()][index]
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
