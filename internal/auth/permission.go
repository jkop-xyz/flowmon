package auth

import (
	"context"
	"fmt"
	"slices"
)

// Permission is one thing a caller may do. Routes ask for a permission, never for a role.
type Permission string

// Permissions. Every /api route declares exactly one.
const (
	Read              Permission = "read"
	PreferencesWrite  Permission = "preferences:write"
	LabelsWrite       Permission = "labels:write"
	NotificationsMute Permission = "notifications:mute"
	RulesWrite        Permission = "rules:write"
	ChannelsWrite     Permission = "channels:write"
	ExportersWrite    Permission = "exporters:write"
	SourcesWrite      Permission = "sources:write"
	LogsRead          Permission = "logs:read"
	// SystemLogs reads Flowmon's own logs (#219); Admins only. Log search leaves them out without it.
	SystemLogs    Permission = "system:logs"
	SettingsWrite Permission = "settings:write"
	Backup        Permission = "backup"
	UsersAdmin    Permission = "users:admin"
)

// Role is a named set of permissions.
type Role string

// Roles.
const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// rolePermissions is the one place that says what each role may do.
var rolePermissions = map[Role][]Permission{
	RoleViewer:   {Read, PreferencesWrite},
	RoleOperator: {Read, PreferencesWrite, LabelsWrite, NotificationsMute, RulesWrite, LogsRead},
	RoleAdmin: {Read, PreferencesWrite, LabelsWrite, NotificationsMute, RulesWrite,
		LogsRead, SystemLogs, ChannelsWrite, ExportersWrite, SourcesWrite, SettingsWrite, Backup, UsersAdmin},
}

// ParseRole reads a role name as stored in the App Store.
func ParseRole(s string) (Role, error) {
	r := Role(s)
	if _, ok := rolePermissions[r]; !ok {
		return "", fmt.Errorf("auth: unknown role %q", s)
	}
	return r, nil
}

// Can reports whether the role grants the permission. An unknown role grants nothing.
func (r Role) Can(p Permission) bool {
	return slices.Contains(rolePermissions[r], p)
}

// Permissions lists what the role grants, in a stable order.
func (r Role) Permissions() []Permission {
	return slices.Clone(rolePermissions[r])
}

// Principal is who a request acts as.
type Principal struct {
	UserID   string
	Username string
	Role     Role
	// MustChangePassword is set while the user signed in with a one-time password. The
	// router refuses every route but the password change until they choose their own.
	MustChangePassword bool
	// MustSetUpTwoFactor is set when the two-factor policy covers the user and they
	// haven't set it up. The router then refuses every route but the setup ones.
	MustSetUpTwoFactor bool
	// Token is set when the request carried a personal API token. The Principal then
	// holds only what both its role and the token grant.
	Token *TokenGrant
}

// TokenGrant is what a personal API token was created to allow.
type TokenGrant struct {
	ID          string
	Name        string
	Permissions []Permission
}

// Can reports whether the Principal holds the permission: its role grants it, and so
// does its token, if the request came with one. The role is the owner's current one,
// so lowering it limits their tokens at once.
func (p Principal) Can(perm Permission) bool {
	if !p.Role.Can(perm) {
		return false
	}
	return p.Token == nil || slices.Contains(p.Token.Permissions, perm)
}

type principalKey struct{}

// WithPrincipal returns ctx carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the Principal a request acts as.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
