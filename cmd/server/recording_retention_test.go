package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordingRouteRequiresAPIKey(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	h := withAuth(ok, "k", "", nil)
	for _, c := range []struct {
		key  string
		want int
	}{{"", 401}, {"errada", 401}, {"k", 200}} {
		r := httptest.NewRequest("GET", "/recordings/abc.mp3", nil)
		if c.key != "" {
			r.Header.Set("X-API-Key", c.key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("key %q: %d, quer %d", c.key, w.Code, c.want)
		}
	}
}

func TestRecordingRetention(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	run := func(env string) (kept map[string]bool) {
		dir := t.TempDir()
		t.Setenv("WACALLS_RECORDING_DIR", dir)
		t.Setenv("WACALLS_RECORDING_RETENTION_DAYS", env)
		for name, age := range map[string]time.Duration{"h47": 47 * time.Hour, "h49": 49 * time.Hour, "d89": 89 * 24 * time.Hour, "d91": 91 * 24 * time.Hour} {
			p := filepath.Join(dir, name)
			os.WriteFile(p, []byte("x"), 0o600)
			ts := time.Now().Add(-age)
			os.Chtimes(p, ts, ts)
		}
		cleanupOldRecordings(log)
		kept = map[string]bool{}
		es, _ := os.ReadDir(dir)
		for _, e := range es {
			kept[e.Name()] = true
		}
		return
	}
	if k := run(""); !k["h47"] || k["h49"] || k["d89"] || k["d91"] {
		t.Errorf("padrão 48h: %v", k)
	}
	if k := run("90"); !k["h47"] || !k["h49"] || !k["d89"] || k["d91"] {
		t.Errorf("90 dias: %v", k)
	}
}
