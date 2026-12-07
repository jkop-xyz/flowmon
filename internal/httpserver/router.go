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

// handle registers h for pattern; the request's Principal must hold perm.
func (rt *router) handle(perm auth.Permission, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, apiRoute{Pattern: pattern, Permission: perm})
	rt.mux.Handle(pattern, requirePermission(perm, pattern == changePasswordPattern, rt.audit.audited(perm, pattern, h)))
}

// handleQuery registers a POST that changes nothing, such as a preview that renders
// what the request sends. It needs perm like any route but isn't audited: an editor
// may call it on every pause in typing.
func (rt *router) handleQuery(perm auth.Permission, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, apiRoute{Pattern: pattern, Permission: perm, Query: true})
	rt.mux.Handle(pattern, requirePermission(perm, false, h))
}

// requirePermission answers 403 unless the request's Principal holds perm. A request
// with no Principal is refused too. A Principal that must change its password is
// refused everywhere but on the route that does it.
func requirePermission(perm auth.Permission, changesPassword bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.PrincipalFrom(r.Context())
		switch {
		case !ok || !p.Can(perm):
			errorJSON(w, http.StatusForbidden, "forbidden")
		case p.MustChangePassword && !changesPassword:
			errorJSON(w, http.StatusForbidden, "password change required")
		default:
			next.ServeHTTP(w, r)
		}
	})
}
