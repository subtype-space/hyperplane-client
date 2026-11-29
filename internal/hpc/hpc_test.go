package hpc

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/subtype-space/hyperplane-client/internal/config"
	"github.com/subtype-space/hyperplane-client/internal/tooling"
)

func TestHeartbeatBodyContainers(t *testing.T) {
	none, _ := json.Marshal(heartbeatBody{})
	if strings.Contains(string(none), "containers") {
		t.Fatalf("nil list must be left out: %s", none)
	}
	empty := []tooling.Container{}
	some, _ := json.Marshal(heartbeatBody{Containers: &empty})
	if !strings.Contains(string(some), `"containers":[]`) {
		t.Fatalf("empty list must be sent: %s", some)
	}
	if !strings.Contains(string(some), `"disk"`) {
		t.Fatalf("health fields must stay at the top level: %s", some)
	}
}

// A failure is logged once when it starts and once when it clears, not on every heartbeat.
func TestBeatLogsChangesOnly(t *testing.T) {
	down := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	c := New(config.Config{ServerURL: srv.URL, DockerSocket: filepath.Join(t.TempDir(), "none.sock")})
	for i := 0; i < 3; i++ {
		c.beat(context.Background())
	}
	down = false
	for i := 0; i < 3; i++ {
		c.beat(context.Background())
	}
	if n := strings.Count(logs.String(), "heartbeat failed"); n != 1 {
		t.Fatalf("want 1 failure line, got %d:\n%s", n, logs.String())
	}
	if n := strings.Count(logs.String(), "heartbeats reaching hyperplane"); n != 1 {
		t.Fatalf("want 1 recovery line, got %d:\n%s", n, logs.String())
	}
}
