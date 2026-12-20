package tooling

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"regexp"
	"syscall"
	"time"

	"github.com/subtype-space/hyperplane-client/internal/config"
)

// MaxContainers caps one heartbeat. hyperplane accepts request bodies up
// to 100 KB, and a larger heartbeat would fail completely.
const MaxContainers = 150

// Compose labels are the only labels sent. Other labels can hold
// configuration that hyperplane does not need.
var sentLabels = []string{"com.docker.compose.project", "com.docker.compose.service"}

type DockerMon struct {
	cfg  config.Config
	http *http.Client
}

// Container is a subset of one entry of Docker's GET /containers/json.
// The JSON keys are the same as Docker's, so hyperplane reads both
// sources with one parser.
type Container struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"`
	Ports   []ContainerPort   `json:"Ports"`
	Labels  map[string]string `json:"Labels,omitempty"`
}

type ContainerPort struct {
	IP          string `json:"IP,omitempty"`
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort,omitempty"`
	Type        string `json:"Type"`
}

func NewDockerMon(cfg config.Config) *DockerMon {
	socket := cfg.DockerSocket
	return &DockerMon{
		cfg: cfg,
		http: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, "unix", socket)
				},
			},
		},
	}
}

// ErrDockerDown: no socket, or nothing listens on it. Docker is not running
// yet, or not installed. ErrDockerDenied: this user cannot open the socket.
var (
	ErrDockerDown   = errors.New("docker is not running")
	ErrDockerDenied = errors.New("permission denied")
)

// ListContainers returns all containers, also stopped ones, from the
// Docker socket.
func (d *DockerMon) ListContainers(ctx context.Context) ([]Container, error) {
	// The host part is ignored. The transport always dials the socket.
	res, err := d.get(ctx, "/containers/json?all=true")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	var containers []Container
	if err := json.NewDecoder(res.Body).Decode(&containers); err != nil {
		return nil, fmt.Errorf("decoding container list: %w", err)
	}
	if len(containers) > MaxContainers {
		containers = containers[:MaxContainers]
	}
	for i := range containers {
		containers[i].Labels = pickLabels(containers[i].Labels)
	}
	// An empty list is not nil, so the heartbeat still says "Docker host, 0 containers".
	if containers == nil {
		containers = []Container{}
	}
	return containers, nil
}

func pickLabels(all map[string]string) map[string]string {
	var out map[string]string
	for _, k := range sentLabels {
		if v, ok := all[k]; ok {
			if out == nil {
				out = map[string]string{}
			}
			out[k] = v
		}
	}
	return out
}

// get sends one GET to the Docker socket. A response that is not 200 is an error.
func (d *DockerMon) get(ctx context.Context, path string) (*http.Response, error) {
	// The host part is ignored. The transport always dials the socket.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := d.http.Do(req)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return nil, fmt.Errorf("%w: nothing at %s", ErrDockerDown, d.cfg.DockerSocket)
	case errors.Is(err, fs.ErrPermission):
		return nil, fmt.Errorf("%w on %s", ErrDockerDenied, d.cfg.DockerSocket)
	case err != nil:
		return nil, fmt.Errorf("docker socket %s: %w", d.cfg.DockerSocket, err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("docker socket %s returned %s", d.cfg.DockerSocket, res.Status)
	}
	return res, nil
}

// MaxLogBytes caps one log answer. hyperplane accepts up to 2 MB.
const MaxLogBytes = 1 << 20

// MaxLogTail is the most lines hyperplane can ask for.
const MaxLogTail = 2000

// A full or short Docker container ID. Anything else never reaches the socket.
var containerID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// ContainerLogs returns the last tail lines of a container's stdout and
// stderr, at most MaxLogBytes, keeping the newest.
func (d *DockerMon) ContainerLogs(ctx context.Context, id string, tail int) (string, error) {
	if !containerID.MatchString(id) {
		return "", fmt.Errorf("invalid container id %q", id)
	}
	if tail < 1 || tail > MaxLogTail {
		return "", fmt.Errorf("tail must be 1 to %d", MaxLogTail)
	}
	res, err := d.get(ctx, fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&tail=%d", id, tail))
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4*MaxLogBytes))
	if err != nil {
		return "", fmt.Errorf("reading logs: %w", err)
	}
	logs := demuxLogs(raw)
	if len(logs) > MaxLogBytes {
		logs = logs[len(logs)-MaxLogBytes:]
		if i := bytes.IndexByte(logs, '\n'); i >= 0 {
			logs = logs[i+1:]
		}
	}
	return string(bytes.TrimRight(logs, "\n")), nil
}

// demuxLogs removes Docker's stream headers. A container without a TTY
// sends frames: 1 byte stream type, 3 zero bytes, 4 bytes big-endian size.
// A TTY container sends raw text.
func demuxLogs(b []byte) []byte {
	if len(b) < 8 || b[0] > 2 || b[1] != 0 || b[2] != 0 || b[3] != 0 {
		return b
	}
	var out []byte
	for len(b) >= 8 {
		size := int(binary.BigEndian.Uint32(b[4:8]))
		b = b[8:]
		size = min(size, len(b))
		out = append(out, b[:size]...)
		b = b[size:]
	}
	return out
}
