package hpc

// main worker loop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/subtype-space/hyperplane-client/internal/auth"
	"github.com/subtype-space/hyperplane-client/internal/config"
	"github.com/subtype-space/hyperplane-client/internal/tooling"
)

// Client runs the check-in loop against the hyperplane control plane.
type Client struct {
	cfg    config.Config
	docker *tooling.DockerMon
	// Last errors, so each failure is logged once when it starts and once
	// when it clears, never on every heartbeat. Keeps the journal small.
	lastDockerErr string
	lastBeatErr   string
	beatOK        bool
}

// heartbeatBody is the health snapshot plus the container list. A nil
// Containers is left out, so hyperplane knows this is not a Docker host.
type heartbeatBody struct {
	tooling.HealthResponse
	Containers *[]tooling.Container `json:"containers,omitempty"`
}

// New creates a Client from the given config.
func New(cfg config.Config) *Client {
	return &Client{cfg: cfg, docker: tooling.NewDockerMon(cfg)}
}

// Run blocks, sending periodic heartbeats until ctx is canceled.
func (c *Client) Run(ctx context.Context) error {
	slog.Info("hpc starting",
		"client_id", c.cfg.ClientID,
		"server_url", c.cfg.ServerURL,
		"interval", c.cfg.HeartbeatInterval,
		"version", c.cfg.Version,
	)

	ticker := time.NewTicker(c.cfg.HeartbeatInterval)
	defer ticker.Stop()

	c.beat(ctx)
	for {
		select {
		case <-ctx.Done():
			slog.Info("hpc shutting down")
			return ctx.Err()
		case <-ticker.C:
			c.beat(ctx)
		}
	}
}

// beat sends one heartbeat and logs only changes: the first success, a new
// error, and recovery.
func (c *Client) beat(ctx context.Context) {
	if err := c.heartbeat(ctx); err != nil {
		if ctx.Err() != nil {
			return // shutting down, not a failure
		}
		if msg := err.Error(); msg != c.lastBeatErr {
			slog.Error("heartbeat failed", "error", err)
			c.lastBeatErr = msg
		}
		return
	}
	if !c.beatOK || c.lastBeatErr != "" {
		slog.Info("heartbeats reaching hyperplane")
		c.beatOK, c.lastBeatErr = true, ""
	}
}

// heartbeat gathers a health snapshot and POSTs it to the control plane.
func (c *Client) heartbeat(ctx context.Context) error {
	health := tooling.GetHealth()
	payload := heartbeatBody{HealthResponse: health}
	if c.cfg.Docker {
		if containers := c.listContainers(ctx); containers != nil {
			payload.Containers = &containers
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.ServerURL+"/api/hyperplane-clients/heartbeat", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.cfg.AuthToken)

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("control plane returned %s", res.Status)
	}
	if res.StatusCode != http.StatusOK {
		return nil
	}

	// Rotated token. Save it before using it, or a restart would come back with a retired one.
	var rotated struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&rotated); err != nil {
		return err
	}
	if err := auth.SaveConfiguration(c.cfg.TokenFile, rotated.Token); err != nil {
		return fmt.Errorf("saving rotated token: %w", err)
	}
	c.cfg.AuthToken = rotated.Token
	return nil
}

// listContainers returns nil if the socket cannot be read. The heartbeat
// is still sent, with host metrics only.
func (c *Client) listContainers(ctx context.Context) []tooling.Container {
	containers, err := c.docker.ListContainers(ctx)
	if err != nil {
		if msg := err.Error(); msg != c.lastDockerErr {
			switch {
			case errors.Is(err, tooling.ErrDockerDown):
				slog.Info("docker not running, sending host metrics only", "error", err)
			case errors.Is(err, tooling.ErrDockerDenied):
				slog.Warn("cannot list docker containers: this user cannot open the socket. Run hpc setup --docker again, or see the README", "error", err)
			default:
				slog.Warn("cannot list docker containers", "error", err)
			}
			c.lastDockerErr = msg
		}
		return nil
	}
	if c.lastDockerErr != "" {
		slog.Info("docker containers readable again")
		c.lastDockerErr = ""
	}
	return containers
}
