package httpserver

import (
	"net/http"

	"github.com/jkop-xyz/flowmon/internal/auth"
)

// router registers the routes behind a session. A route can only be added with the
// permission it needs, and the handler never runs without it: nothing under /api/ is
// reachable by default.
type router struct {
	mux *http.ServeMux
	// audit records every successful write.
	audit  *auditLog
	routes []apiRoute
}

// apiRoute is one registered route and the permission it asks for.
type apiRoute struct {
	Pattern    string
	Permission auth.Permission
	// Query marks a POST that only computes an answer, such as a preview: it changes
	// nothing, so it leaves no audit entry.
	Query bool
}

func newRouter(audit *auditLog) *router { return &router{mux: http.NewServeMux(), audit: audit} }

// changePasswordPattern is the one route a user with a one-time password may call
// (besides the session and logout endpoints, which sit outside the router).
const changePasswordPattern = "POST /api/me/password"

// twoFactorSetupPatterns are the routes, besides the password change, a user who must
// set up two-factor sign-in may call.
var twoFactorSetupPatterns = map[string]bool{
	"GET /api/me/2fa":         true,
	"POST /api/me/2fa/setup":  true,
	"POST /api/me/2fa/enable": true,
}

// handle registers h for pattern; the request's Principal must hold perm.
func (rt *router) handle(perm auth.Permission, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, apiRoute{Pattern: pattern, Permission: perm})
	gate := routeGate{password: pattern == changePasswordPattern, twoFactor: pattern == changePasswordPattern || twoFactorSetupPatterns[pattern]}
	rt.mux.Handle(pattern, requirePermission(perm, gate, rt.audit.audited(perm, pattern, h)))
}

// routeGate says which restricted Principals a route is open to.
type routeGate struct {
	// password: a user who must change their password may call it.
	password bool
	// twoFactor: a user who must set up two-factor sign-in may call it.
	twoFactor bool
}

// handleQuery registers a POST that changes nothing, such as a preview that renders
// what the request sends. It needs perm like any route but isn't audited: an editor
// may call it on every pause in typing.
func (rt *router) handleQuery(perm auth.Permission, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, apiRoute{Pattern: pattern, Permission: perm, Query: true})
	rt.mux.Handle(pattern, requirePermission(perm, routeGate{}, h))
}

// refusal says why p may not use a route that needs perm, or "" when it may. A Principal
// that must change its password, or set up two-factor sign-in, is refused everywhere but on
// the routes that do it. ok is false for a request with no Principal.
func refusal(p auth.Principal, ok bool, perm auth.Permission, gate routeGate) string {
	switch {
	case !ok || !p.Can(perm):
		return "forbidden"
	case p.MustChangePassword && !gate.password:
		return "password change required"
	case p.MustSetUpTwoFactor && !gate.twoFactor:
		return "two-factor setup required"
	}
	return ""
}

// requirePermission answers 403 unless refusal lets the request's Principal through.
func requirePermission(perm auth.Permission, gate routeGate, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.PrincipalFrom(r.Context())
		if why := refusal(p, ok, perm, gate); why != "" {
			errorJSON(w, http.StatusForbidden, why)
			return
		}
		next.ServeHTTP(w, r)
	})
}
