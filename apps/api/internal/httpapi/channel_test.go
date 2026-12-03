package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dofusdb/api/internal/fight"
	"dofusdb/api/internal/game"
	"dofusdb/api/internal/gametest"
	"dofusdb/api/internal/release"
	"dofusdb/api/internal/store"
	"dofusdb/api/internal/updater"
)

func TestSwitchRoutesCatalogueImagesAndFightTogether(t *testing.T) {
	dir := t.TempDir()
	cache := func(root, label string) *store.Store {
		t.Helper()
		st, err := store.Open(filepath.Join(root, "dofus.db"))
		if err != nil {
			t.Fatal(err)
		}
		ds := gametest.Dataset()
		ds.Items[0].Name = game.Texts{"fr": label}
		if err := st.Import(context.Background(), ds, "2026-01-01T00:00:00Z"); err != nil {
			st.Close()
			t.Fatal(err)
		}
		folder := filepath.Join(root, "images", "items")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(folder, "1.png")
		if err := os.WriteFile(file, []byte(label), 0o644); err != nil {
			t.Fatal(err)
		}
		now := time.Unix(1_750_000_000, 0)
		if err := os.Chtimes(file, now, now); err != nil {
			t.Fatal(err)
		}
		return st
	}
	stable := cache(dir, "Stable")
	t.Cleanup(func() { stable.Close() })
	beta := cache(filepath.Join(dir, updater.Beta), "Beta!!")
	if err := beta.Close(); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New(log, Access{LocalOnly: true}, "")
	up := updater.New(stable, release.NewClient(release.DefaultRepo, ""), updater.Options{DataDir: dir}, log, srv.SetDataset)
	t.Cleanup(func() { up.Close() })
	srv.SetUpdater(up)
	if err := up.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	switchTo := func(channel string) {
		t.Helper()
		var status updater.Status
		code := postJSON(t, ts.URL+"/api/data/channel", `{"channel":"`+channel+`"}`, &status)
		if code != http.StatusAccepted {
			t.Fatalf("select %s: %d", channel, code)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			getJSON(t, ts.URL+"/api/data/status", &status)
			if status.Channel == channel && status.State == updater.StateIdle {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("failed to load %s: %+v", channel, status)
	}
	checkItems := func(query string) {
		t.Helper()
		var items struct{ Total int }
		getJSON(t, ts.URL+"/api/items?lang=fr&q="+query, &items)
		if items.Total != 1 {
			t.Errorf("search using %q: found %d items", query, items.Total)
		}
	}
	icon := func(etag, want string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/images/items/1.png", nil)
		if err != nil {
			t.Fatal(err)
		}
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK || string(body) != want {
			t.Fatalf("icon: got %d %q (%v), want %q", resp.StatusCode, body, err, want)
		}
		return resp.Header.Get("ETag")
	}
	checkItems("Stable")
	etag := icon("", "Stable")
	var original fightDTO
	if code := postJSON(t, ts.URL+"/api/fight", `{"level":150}`, &original); code != http.StatusOK {
		t.Fatalf("start stable fight: %d", code)
	}
	switchTo(updater.Beta)
	checkItems("Beta")
	icon(etag, "Beta!!")
	var response apiError
	oldAction, err := json.Marshal(fightRequest{
		State: original.State, Action: &fightAction{Type: "begin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if code := postJSON(t, ts.URL+"/api/fight", string(oldAction), &response); code != http.StatusConflict || response.Error != "fight_catalogue_changed" {
		t.Fatalf("old fight on beta: %d %+v", code, response)
	}
	var fresh fightDTO
	postJSON(t, ts.URL+"/api/fight", `{"level":150}`, &fresh)
	if fresh.State == nil || fresh.State.Catalogue == original.State.Catalogue || fresh.State.Phase != fight.PhasePlacement {
		t.Fatalf("expected a fresh beta fight: %+v", fresh.State)
	}
	switchTo(updater.Stable)
	checkItems("Stable")
}
