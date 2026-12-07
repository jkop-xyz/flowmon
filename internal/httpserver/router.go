package httpserver

import (
	"net/http"

	"github.com/jkop-xyz/flowmon/internal/auth"
)

// router registers the routes behind a session. A route can only be added with the
// permission it needs, and the handler never runs without it: nothing under /api/ is
// reachable by default.
type router struct {
	mux    *http.ServeMux
	routes []apiRoute
}

// apiRoute is one registered route and the permission it asks for.
type apiRoute struct {
	Pattern    string
	Permission auth.Permission
}

func newRouter() *router { return &router{mux: http.NewServeMux()} }

// handle registers h for pattern; the request's Principal must hold perm.
func (rt *router) handle(perm auth.Permission, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, apiRoute{pattern, perm})
	rt.mux.Handle(pattern, requirePermission(perm, h))
}

// requirePermission answers 403 unless the request's Principal holds perm. A request
// with no Principal is refused too.
func requirePermission(perm auth.Permission, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := auth.PrincipalFrom(r.Context()); !ok || !p.Can(perm) {
			errorJSON(w, http.StatusForbidden, "forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}
