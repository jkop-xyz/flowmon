package httpserver

import (
	"context"
	"net/http"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/notify"
)

// NotificationUsers manages users as Recipients. *notify.Users implements it.
type NotificationUsers interface {
	Sync(ctx context.Context) error
	Directory(ctx context.Context) ([]notify.UserRef, error)
	Settings(ctx context.Context, id string) (notify.UserSettings, error)
	SetSettings(ctx context.Context, id string, in notify.SettingsUpdate) (notify.UserSettings, error)
	Has(ctx context.Context, id string) (bool, error)
	EmailChannel(ctx context.Context) (string, error)
	SetEmailChannel(ctx context.Context, id string) error
}

// syncNotificationUsers refreshes the Flow Store's copy of the users after one changed. The
// change itself is made, so a failure here is logged: the periodic refresh catches up.
func syncNotificationUsers(ctx context.Context, opts Options) {
	if opts.NotificationUsers == nil {
		return
	}
	if err := opts.NotificationUsers.Sync(ctx); err != nil {
		opts.Logger.Warn("refreshing the users' notification settings", "err", err)
	}
}

// userScope is whose notification settings a set of routes works on.
type userScope struct {
	// prefix is the path the routes sit under.
	prefix string
	// read and write are what the routes need: your own are your preferences, other
	// people's are for admins.
	read, write auth.Permission
	// who returns the id of the user the request is about.
	who func(r *http.Request) string
}

// registerUserNotifications adds the routes for users as Recipients: the list of users
// to pick from, the SMTP Channel their email goes through, and each user's notification
// settings and personal Channels. A personal Channel is the owner's and the admins': every
// route here and in registerNotifications looks Channels up by owner, so one that isn't
// yours is not found.
func registerUserNotifications(rt *router, opts Options) {
	available := func(w http.ResponseWriter) bool {
		if opts.Notifications == nil || opts.NotificationUsers == nil {
			errorJSON(w, http.StatusServiceUnavailable, "notifications are not available")
			return false
		}
		return true
	}
	rt.handle(auth.Read, "GET /api/notifications/users", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		users, err := opts.NotificationUsers.Directory(r.Context())
		if channelError(w, opts, "listing the users", err) {
			return
		}
		writeJSON(w, http.StatusOK, users)
	})
	rt.handle(auth.Read, "GET /api/notifications/user-email", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		id, err := opts.NotificationUsers.EmailChannel(r.Context())
		if channelError(w, opts, "reading the email Channel for users", err) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"channel": id})
	})
	rt.handle(auth.ChannelsWrite, "PUT /api/notifications/user-email", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Channel string `json:"channel"`
		}
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		if channelError(w, opts, "choosing the email Channel for users", opts.NotificationUsers.SetEmailChannel(r.Context(), req.Channel)) {
			return
		}
		opts.Logger.Info("email Channel for users chosen", "channel", req.Channel, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, map[string]string{"channel": req.Channel})
	})

	mountUserNotifications(rt, opts, available, userScope{
		prefix: "/api/me/notifications", read: auth.Read, write: auth.PreferencesWrite,
		who: func(r *http.Request) string { p, _ := auth.PrincipalFrom(r.Context()); return p.UserID },
	})
	mountUserNotifications(rt, opts, available, userScope{
		prefix: "/api/users/{id}/notifications", read: auth.UsersAdmin, write: auth.UsersAdmin,
		who: func(r *http.Request) string { return r.PathValue("id") },
	})
}

// refuseToken answers 403 to a request made with an API token, for a change to where a
// user's messages go. A token, like a two-factor setting, mustn't be able to send them
// somewhere else.
func refuseToken(w http.ResponseWriter, r *http.Request, what string) bool {
	if p, _ := auth.PrincipalFrom(r.Context()); p.Token != nil {
		errorJSON(w, http.StatusForbidden, what+" can't be changed with an API token")
		return true
	}
	return false
}

func mountUserNotifications(rt *router, opts Options, available func(http.ResponseWriter) bool, sc userScope) {
	// known answers 404 for a user that isn't in the Flow Store's copy. A user can be
	// missing from it for a moment after being created, so it asks for a refresh once.
	known := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		if !available(w) {
			return "", false
		}
		id := sc.who(r)
		ok, err := opts.NotificationUsers.Has(r.Context(), id)
		if err == nil && !ok {
			syncNotificationUsers(r.Context(), opts)
			ok, err = opts.NotificationUsers.Has(r.Context(), id)
		}
		if channelError(w, opts, "reading notification settings", err) {
			return "", false
		}
		if !ok {
			errorJSON(w, http.StatusNotFound, notify.ErrNoUser.Error())
			return "", false
		}
		return id, true
	}
	rt.handle(sc.read, "GET "+sc.prefix, func(w http.ResponseWriter, r *http.Request) {
		id, ok := known(w, r)
		if !ok {
			return
		}
		s, err := opts.NotificationUsers.Settings(r.Context(), id)
		if channelError(w, opts, "reading notification settings", err) {
			return
		}
		writeJSON(w, http.StatusOK, s)
	})
	rt.handle(sc.write, "PUT "+sc.prefix, func(w http.ResponseWriter, r *http.Request) {
		var req notify.SettingsUpdate
		if !readJSON(w, r, &req) {
			return
		}
		id, ok := known(w, r)
		if !ok {
			return
		}
		s, err := opts.NotificationUsers.SetSettings(r.Context(), id, req)
		if channelError(w, opts, "saving notification settings", err) {
			return
		}
		opts.Logger.Info("notification settings saved", "user", s.Username, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, s)
	})
	rt.handle(sc.write, "POST "+sc.prefix+"/channels", func(w http.ResponseWriter, r *http.Request) {
		var req channelJSON
		if refuseToken(w, r, "personal Channels") || !readJSON(w, r, &req) {
			return
		}
		id, ok := known(w, r)
		if !ok {
			return
		}
		st, err := opts.Notifications.CreateFor(r.Context(), id, req.input())
		if channelError(w, opts, "adding a personal notification channel", err) {
			return
		}
		opts.Logger.Info("personal notification channel added", "channel", st.ID, "kind", st.Kind, "user", id, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, st)
	})
	rt.handle(sc.write, "PUT "+sc.prefix+"/channels/{channel}", func(w http.ResponseWriter, r *http.Request) {
		var req channelJSON
		if refuseToken(w, r, "personal Channels") || !readJSON(w, r, &req) {
			return
		}
		id, ok := known(w, r)
		if !ok {
			return
		}
		st, err := opts.Notifications.UpdateFor(r.Context(), id, r.PathValue("channel"), req.input())
		if channelError(w, opts, "saving a personal notification channel", err) {
			return
		}
		opts.Logger.Info("personal notification channel saved", "channel", st.ID, "kind", st.Kind, "user", id, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, st)
	})
	rt.handle(sc.write, "DELETE "+sc.prefix+"/channels/{channel}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := known(w, r)
		if !ok {
			return
		}
		if channelError(w, opts, "deleting a personal notification channel", opts.Notifications.DeleteFor(r.Context(), id, r.PathValue("channel"))) {
			return
		}
		opts.Logger.Info("personal notification channel deleted", "channel", r.PathValue("channel"), "user", id, "by", currentUser(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
	// Sending a test changes nothing Flowmon keeps, but it sends a message through the
	// user's settings, so it needs the same permission as the rest.
	rt.handle(sc.write, "POST "+sc.prefix+"/channels/test", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
			channelJSON
		}
		if !readJSON(w, r, &req) {
			return
		}
		id, ok := known(w, r)
		if !ok {
			return
		}
		testOutcome(w, opts, "testing a personal notification channel", opts.Notifications.TestInputFor(r.Context(), id, req.ID, req.input()))
	})
	rt.handle(sc.write, "POST "+sc.prefix+"/channels/{channel}/test", func(w http.ResponseWriter, r *http.Request) {
		id, ok := known(w, r)
		if !ok {
			return
		}
		testOutcome(w, opts, "testing a personal notification channel", opts.Notifications.TestFor(r.Context(), id, r.PathValue("channel")))
	})
}
