package updater

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dofusdb/api/internal/gametest"
	"dofusdb/api/internal/release"
	"dofusdb/api/internal/store"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func readyStore(t *testing.T, dir, version string) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "dofus.db"))
	if err != nil {
		t.Fatal(err)
	}
	ds := gametest.Dataset()
	ds.Version = version
	if err := st.Import(context.Background(), ds, "2026-01-01T00:00:00Z"); err != nil {
		st.Close()
		t.Fatal(err)
	}
	return st
}

func idleStatus(t *testing.T, u *Updater) Status {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if status := u.Status(); status.State == StateIdle {
			return status
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("data updater did not finish")
	return Status{}
}

func TestCachedChannelsSwitchAndRestoreOffline(t *testing.T) {
	dir := t.TempDir()
	st := readyStore(t, dir, "3.7.14.18")
	t.Cleanup(func() { st.Close() })
	beta := readyStore(t, filepath.Join(dir, Beta), "3.8.6.15")
	beta.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := release.NewClient(release.DefaultRepo, "")
	client.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("A cached channel tried to download another release")
		return nil, errors.New("offline")
	})
	open := func() *Updater {
		t.Helper()
		u := New(st, client, Options{DataDir: dir}, log, nil)
		t.Cleanup(func() { u.Close() })
		if err := u.Restore(context.Background()); err != nil {
			t.Fatal(err)
		}
		return u
	}
	u := open()
	if status := u.Status(); status.Channel != Stable {
		t.Fatalf("default channel: %+v", status)
	}
	if err := u.StartSwitch(Beta); err != nil {
		t.Fatal(err)
	}
	if status := idleStatus(t, u); status.Channel != Beta || status.InstalledVersion != "3.8.6.15" || status.Error != "" {
		t.Fatalf("cached beta: %+v", status)
	}
	restarted := open()
	if status := restarted.Status(); status.Channel != Beta || status.InstalledVersion != "3.8.6.15" {
		t.Fatalf("restored channel: %+v", status)
	}
	if err := restarted.StartSwitch(Stable); err != nil {
		t.Fatal(err)
	}
	if status := idleStatus(t, restarted); status.Channel != Stable || status.InstalledVersion != "3.7.14.18" || status.Error != "" {
		t.Fatalf("cached stable: %+v", status)
	}
	if channel, err := st.Meta(store.MetaDataChannel); err != nil || channel != Stable {
		t.Fatalf("persisted channel %q (%v)", channel, err)
	}
	if err := restarted.StartSwitch("next"); !errors.Is(err, ErrChannel) {
		t.Fatalf("accepted unknown channel: %v", err)
	}
}

func TestUnavailableBetaLeavesStableReady(t *testing.T) {
	dir := t.TempDir()
	st := readyStore(t, dir, "stable-fixture")
	t.Cleanup(func() { st.Close() })
	client := release.NewClient(release.DefaultRepo, "")
	requested := make(chan string, 1)
	fail := make(chan struct{})
	client.HTTP.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requested <- req.URL.Path
		select {
		case <-fail:
			return &http.Response{Status: "503 Unavailable", StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})
	u := New(st, client, Options{DataDir: dir}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	t.Cleanup(func() { u.Close() })
	if err := u.StartSwitch(Beta); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-requested:
		if path != "/repos/"+release.BetaRepo+"/releases/latest" {
			t.Fatalf("wrong release source %s", path)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("beta request did not start")
	}
	if status := u.Status(); !status.Ready || status.Channel != Stable || status.TargetChannel != Beta || status.State != StateUpdating {
		t.Fatalf("stable during switch: %+v", status)
	}
	if err := u.StartSwitch(Stable); !errors.Is(err, ErrBusy) {
		t.Fatalf("accepted concurrent change: %v", err)
	}
	close(fail)
	if status := idleStatus(t, u); status.Channel != Stable || !status.Ready || status.TargetChannel != Beta || status.Error == "" {
		t.Fatalf("stable after failure: %+v", status)
	}
	if channel, _ := st.Meta(store.MetaDataChannel); channel == Beta {
		t.Fatal("failed switch changed the saved selection")
	}
}
