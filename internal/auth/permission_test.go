package auth

import (
	"slices"
	"testing"
)

// The role table from issue #181: a permission is granted to the roles that are listed.
func TestRoleTable(t *testing.T) {
	table := []struct {
		perm                    Permission
		viewer, operator, admin bool
	}{
		{Read, true, true, true},
		{PreferencesWrite, true, true, true},
		{LabelsWrite, false, true, true},
		{NotificationsMute, false, true, true},
		{RulesWrite, false, true, true},
		{LogsRead, false, true, true},
		{SystemLogs, false, false, true},
		{ChannelsWrite, false, false, true},
		{ExportersWrite, false, false, true},
		{SourcesWrite, false, false, true},
		{SettingsWrite, false, false, true},
		{Backup, false, false, true},
		{UsersAdmin, false, false, true},
	}
	for _, row := range table {
		for role, want := range map[Role]bool{RoleViewer: row.viewer, RoleOperator: row.operator, RoleAdmin: row.admin} {
			if got := role.Can(row.perm); got != want {
				t.Errorf("%s can %s = %v, want %v", role, row.perm, got, want)
			}
			if got := slices.Contains(role.Permissions(), row.perm); got != want {
				t.Errorf("%s lists %s = %v, want %v", role, row.perm, got, want)
			}
		}
	}
	if Role("").Can(Read) || Role("root").Can(Read) {
		t.Error("an unknown role grants nothing")
	}
}

func TestParseRole(t *testing.T) {
	for _, s := range []string{"admin", "operator", "viewer"} {
		if r, err := ParseRole(s); err != nil || string(r) != s {
			t.Errorf("%s: %q, %v", s, r, err)
		}
	}
	if _, err := ParseRole("owner"); err == nil {
		t.Error("unknown role accepted")
	}
}

// A token narrows its owner's role and never widens it.
func TestPrincipalWithTokenHoldsTheIntersection(t *testing.T) {
	tok := &TokenGrant{Permissions: []Permission{Read, Backup}}
	for _, c := range []struct {
		role Role
		perm Permission
		want bool
	}{
		{RoleAdmin, Read, true},
		{RoleAdmin, Backup, true},
		{RoleAdmin, UsersAdmin, false},
		{RoleViewer, Backup, false},
		{RoleViewer, PreferencesWrite, false},
	} {
		if got := (Principal{Role: c.role, Token: tok}).Can(c.perm); got != c.want {
			t.Errorf("%s with token can %s = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
}
