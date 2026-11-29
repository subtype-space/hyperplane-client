package tooling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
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

// ListContainers returns all containers, also stopped ones, from the
// Docker socket. It returns nil and no error when there is no socket,
// because then this machine is not a Docker host.
func (d *DockerMon) ListContainers(ctx context.Context) ([]Container, error) {
	if _, err := os.Stat(d.cfg.DockerSocket); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	// The host part is ignored. The transport always dials the socket.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/json?all=true", nil)
	if err != nil {
		return nil, err
	}
	res, err := d.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker socket %s: %w", d.cfg.DockerSocket, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("docker socket %s returned %s", d.cfg.DockerSocket, res.Status)
	}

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
