package hpc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

// hyperplane hands out one log request on the poll, hpc reads the logs and posts them back.
func TestLogRequestRoundTrip(t *testing.T) {
	id := strings.Repeat("b", 64)
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	docker := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello from " + strings.Split(r.URL.Path, "/")[2][:4]))
	})}
	go docker.Serve(ln)
	defer docker.Close()

	got := make(chan string, 1)
	var sent bool
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hyperplane-clients/requests":
			mu.Lock()
			first := !sent
			sent = true
			mu.Unlock()
			if !first {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			json.NewEncoder(w).Encode(logRequest{ID: "0123456789abcdef", Type: "logs", ContainerID: id, Tail: 10})
		case r.Method == http.MethodPost && r.URL.Path == "/api/hyperplane-clients/requests/0123456789abcdef":
			b, _ := io.ReadAll(r.Body)
			got <- r.Header.Get("Content-Type") + "|" + string(b)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := New(config.Config{ServerURL: srv.URL, AuthToken: "tok", Docker: true, DockerSocket: sock, HeartbeatInterval: time.Second})
	go c.serveRequests(ctx)
	select {
	case body := <-got:
		if body != "text/plain; charset=utf-8|hello from bbbb" {
			t.Fatalf("got %q", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
	}
}
