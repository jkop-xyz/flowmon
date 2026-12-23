package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
)

func signedIn(t *testing.T, m *Manager) *httptest.ResponseRecorder {
	t.Helper()
	w, err := login(m, "admin", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// A request reads its session, then waits to extend it while the App Store is being
// written. Whatever ends the session in that write, the request doesn't cache what it read.
func TestARequestUnderWayDoesNotBringAnEndedSessionBack(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(m *Manager, s *appstore.Store, userID, key string) error{
		"password changed": func(m *Manager, s *appstore.Store, userID, _ string) error {
			err := s.SetPassword(ctx, userID, "x")
			m.Revoke(userID)
			return err
		},
		"session ended": func(m *Manager, _ *appstore.Store, _, key string) error { return m.EndSession(ctx, key) },
		"other sessions ended": func(m *Manager, _ *appstore.Store, userID, _ string) error {
			return m.EndOtherSessions(ctx, userID, "another")
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.db")
			s, err := appstore.Open(ctx, appstore.Config{Driver: appstore.SQLite, Path: path})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			hash, _ := HashPassword("correct horse battery")
			u, err := s.CreateUser(ctx, "admin", hash, "admin", t0)
			if err != nil {
				t.Fatal(err)
			}
			m := NewManager(func() *appstore.Store { return s }, Options{Now: func() time.Time { return t0 }})
			r := withCookie(signedIn(t, m))

			// Someone else writes, so both the request and what ends the session wait.
			other, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			other.SetMaxOpenConns(1)
			if _, err := other.Exec(`BEGIN IMMEDIATE`); err != nil {
				t.Fatal(err)
			}
			// The ones that have waited longer look for their turn less often, so the change
			// gets in before most requests that started first, and after most that didn't.
			var wg sync.WaitGroup
			requests := func() {
				for range 4 {
					wg.Go(func() { _, _ = m.Authenticate(ctx, r) })
				}
			}
			requests()
			time.Sleep(300 * time.Millisecond)
			wg.Go(func() {
				if err := end(m, s, u.ID, m.TokenHash(r)); err != nil {
					t.Error(err)
				}
			})
			time.Sleep(10 * time.Millisecond)
			requests()
			time.Sleep(10 * time.Millisecond)
			if _, err := other.Exec(`COMMIT`); err != nil {
				t.Fatal(err)
			}
			wg.Wait()
			if _, err := m.Authenticate(ctx, r); !errors.Is(err, ErrNoSession) {
				t.Errorf("the ended session is let in: %v", err)
			}
		})
	}
}

func TestSessionsEndedByAnotherProcessLeaveTheCache(t *testing.T) {
	ctx := context.Background()
	m, s, _ := setup(t)
	r := withCookie(signedIn(t, m))
	if _, err := m.Authenticate(ctx, r); err != nil {
		t.Fatal(err)
	}
	m.dropEnded(ctx)
	if len(m.cache) != 1 {
		t.Fatal("a session that hasn't ended left the cache")
	}
	// `flowmon admin reset-password` writes to the App Store and can't call Revoke.
	u, _ := s.UserByUsername(ctx, "admin")
	hash, _ := HashPassword("brand new password")
	if err := s.SetPassword(ctx, u.ID, hash); err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { m.Watch(wctx, time.Millisecond); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := m.Authenticate(ctx, r); errors.Is(err, ErrNoSession) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the session is still let in")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestMadeUpCookiesDoNotKeepSessionsOutOfTheCache(t *testing.T) {
	ctx := context.Background()
	m, _, _ := setup(t)
	before := m.revokes
	r := req("192.168.88.44:5000", nil)
	r.AddCookie(m.cookie(r, "made up", t0.Add(time.Hour)))
	if _, err := m.Authenticate(ctx, r); !errors.Is(err, ErrNoSession) {
		t.Fatal(err)
	}
	if m.revokes != before {
		t.Error("a made-up cookie counts as an ended session")
	}
}

// The password changes after a sign-in has checked the one it was given, and before it has
// its session. The sign-in gets none.
func TestASignInEndsWhenThePasswordChangesMeanwhile(t *testing.T) {
	ctx := context.Background()
	s, err := appstore.Open(ctx, appstore.Config{Driver: appstore.SQLite, Path: filepath.Join(t.TempDir(), "a.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hash, _ := HashPassword("correct horse battery")
	u, err := s.CreateUser(ctx, "admin", hash, "admin", t0)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	m := NewManager(func() *appstore.Store {
		if asked++; asked == 2 { // for the session; the first is for the user
			if err := s.SetPassword(ctx, u.ID, "x"); err != nil {
				t.Error(err)
			}
		}
		return s
	}, Options{Now: func() time.Time { return t0 }})
	w, err := login(m, "admin", "correct horse battery")
	if !errors.Is(err, ErrBadCredentials) || len(w.Result().Cookies()) > 0 {
		t.Errorf("signed in: %v, cookies %v", err, w.Result().Cookies())
	}
	if asked != 2 {
		t.Errorf("the store was asked for %d times, so this test changes the password at the wrong time", asked)
	}
	if left, err := s.UserSessions(ctx, u.ID, t0); err != nil || len(left) > 0 {
		t.Errorf("%d sessions: %v", len(left), err)
	}
}
