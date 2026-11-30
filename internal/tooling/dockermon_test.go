package tooling

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/subtype-space/hyperplane-client/internal/config"
)

// fakeDocker serves body at /containers/json on a unix socket and returns the socket path.
func fakeDocker(t *testing.T, body string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" || r.URL.Query().Get("all") != "true" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

// Docker not running yet and no permission are different errors.
func TestListContainersErrors(t *testing.T) {
	d := NewDockerMon(config.Config{DockerSocket: filepath.Join(t.TempDir(), "missing.sock")})
	if _, err := d.ListContainers(context.Background()); !errors.Is(err, ErrDockerDown) {
		t.Fatalf("missing socket: %v", err)
	}
	sock := fakeDocker(t, `[]`)
	if err := os.Chmod(sock, 0); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		d = NewDockerMon(config.Config{DockerSocket: sock})
		if _, err := d.ListContainers(context.Background()); !errors.Is(err, ErrDockerDenied) {
			t.Fatalf("unreadable socket: %v", err)
		}
	}
}

func TestListContainersEmpty(t *testing.T) {
	d := NewDockerMon(config.Config{DockerSocket: fakeDocker(t, `[]`)})
	got, err := d.ListContainers(context.Background())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("want empty non-nil list; got %#v, %v", got, err)
	}
}

func TestListContainersLabels(t *testing.T) {
	body := `[{"Id":"abc","Names":["/web"],"Image":"nginx","State":"running","Status":"Up","Created":1,
		"Ports":[{"PrivatePort":80,"PublicPort":8080,"Type":"tcp"}],
		"Labels":{"com.docker.compose.project":"shop","traefik.http.middlewares.a.basicauth.users":"x:$apr1$"}}]`
	d := NewDockerMon(config.Config{DockerSocket: fakeDocker(t, body)})
	got, err := d.ListContainers(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if len(got[0].Labels) != 1 || got[0].Labels["com.docker.compose.project"] != "shop" {
		t.Fatalf("labels not filtered: %v", got[0].Labels)
	}
	if got[0].Ports[0].PublicPort != 8080 {
		t.Fatalf("ports: %v", got[0].Ports)
	}
}
