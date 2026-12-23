package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/config"
	"github.com/jkop-xyz/flowmon/internal/setup"
)

// downAppStore is a Flowmon whose configured App Store can't be opened until bringBack
// runs, with setup offering to choose another.
type downAppStore struct {
	cfg       config.Config
	holder    *appstore.Holder
	setup     *setup.Controller
	opened    atomic.Int32
	bringBack func()
}

func startWithAppStoreDown(ctx context.Context, t *testing.T, dir string) *downAppStore {
	t.Helper()
	d := &downAppStore{cfg: config.Config{DataDir: dir}, holder: &appstore.Holder{}}
	// A file where the store's folder belongs keeps it from opening.
	blocked := filepath.Join(dir, "old")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.bringBack = func() {
		if err := os.Remove(blocked); err != nil {
			t.Fatal(err)
		}
	}
	if err := setup.Save(bootstrapPath(d.cfg), setup.File{Database: setup.Database{Driver: appstore.SQLite, Path: filepath.Join(blocked, "old.db")}}); err != nil {
		t.Fatal(err)
	}
	c, _, err := appStoreConfig(d.cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.setup = setup.New(setup.Options{Holder: d.holder, BootstrapPath: bootstrapPath(d.cfg), DefaultSQLitePath: defaultSQLite(d.cfg)})
	openAppStore(ctx, slog.New(slog.DiscardHandler), c, d.holder, func(*appstore.Store) { d.opened.Add(1) })
	return d
}

func (d *downAppStore) choose(ctx context.Context) error {
	return d.setup.ConfigureDatabase(ctx, d.setup.Token(), setup.Database{Driver: appstore.SQLite})
}

// check fails unless the store in use is the one bootstrap.json names, so a restart opens it again.
func (d *downAppStore) check(t *testing.T) {
	t.Helper()
	c, _, err := appStoreConfig(d.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.holder.Get().Location(); got != c.Redacted() {
		t.Errorf("the App Store in use is %s, and bootstrap.json names %s", got, c.Redacted())
	}
}

// synctest also fails these tests when a store is left open: its connection opener is a
// goroutine of the bubble.

func TestLateAppStoreDoesNotReplaceTheChosenOne(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		d := startWithAppStoreDown(ctx, t, dir)
		if err := d.choose(ctx); err != nil {
			t.Fatal(err)
		}
		chosen := d.holder.Get()
		defer chosen.Close()
		d.bringBack()
		time.Sleep(2 * time.Minute)
		if got := d.holder.Get(); got != chosen {
			t.Errorf("%s replaced the chosen %s", got.Location(), chosen.Location())
			got.Close()
		}
		if n := d.opened.Load(); n != 0 {
			t.Errorf("the late store was set up %d times", n)
		}
		d.check(t)
	})
}

func TestAppStoreThatComesBackIsUsed(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		d := startWithAppStoreDown(ctx, t, dir)
		d.bringBack()
		time.Sleep(time.Minute)
		if n := d.opened.Load(); n != 1 {
			t.Fatalf("the store was set up %d times", n)
		}
		defer d.holder.Get().Close()
		if err := d.choose(ctx); !errors.Is(err, setup.ErrWrongStep) {
			t.Errorf("choosing after it came back: %v", err)
		}
		d.check(t)
	})
}

// The late store opens in the same moment as the one the user picked. Either may win, but
// then it is the one bootstrap.json names, and the other is closed.
func TestLateAppStoreAndTheChosenOneAtOnce(t *testing.T) {
	for range 30 {
		dir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			d := startWithAppStoreDown(ctx, t, dir)
			d.bringBack()
			time.Sleep(30 * time.Second)
			err := d.choose(ctx)
			synctest.Wait()
			defer d.holder.Get().Close()
			late := d.holder.Get().Location() != "sqlite:"+defaultSQLite(d.cfg)
			switch {
			case late && !errors.Is(err, setup.ErrWrongStep):
				t.Errorf("the late store won and choosing answered %v", err)
			case !late && err != nil:
				t.Errorf("the chosen store won and choosing answered %v", err)
			case late != (d.opened.Load() == 1):
				t.Errorf("late store won: %v; set up %d times", late, d.opened.Load())
			}
			d.check(t)
		})
	}
}
