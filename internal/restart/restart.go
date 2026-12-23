// Package restart restarts the Authelia container through the Docker Engine API after configuration.yml changes.
// Authelia reloads users_database.yml itself (watch: true) but needs a restart for access rules and OIDC clients.
package restart

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Status is what the UI shows.
type Status struct {
	Enabled     bool       `json:"enabled"`
	Container   string     `json:"container,omitempty"`
	Pending     bool       `json:"pending"`
	ScheduledAt *time.Time `json:"scheduledAt,omitempty"`
	LastRestart *time.Time `json:"lastRestart,omitempty"`
	LastError   string     `json:"lastError,omitempty"`
}

type Restarter struct {
	client    *http.Client
	base      string
	container string
	delay     time.Duration

	mu          sync.Mutex
	timer       *time.Timer
	pending     bool
	scheduledAt time.Time
	lastRestart time.Time
	lastError   string
}

// New returns nil when container is empty (feature off). dockerHost is unix:///path or tcp://host:port.
func New(dockerHost, container string, delay time.Duration) (*Restarter, error) {
	if container == "" {
		return nil, nil
	}
	if dockerHost == "" {
		dockerHost = "unix:///var/run/docker.sock"
	}
	u, err := url.Parse(dockerHost)
	if err != nil {
		return nil, fmt.Errorf("invalid DOCKER_HOST: %w", err)
	}
	r := &Restarter{container: container, delay: delay}
	switch u.Scheme {
	case "unix":
		path := u.Path
		r.base = "http://docker"
		r.client = &http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", path)
			},
		}}
	case "tcp", "http":
		r.base = "http://" + u.Host
		r.client = &http.Client{Timeout: 90 * time.Second}
	default:
		return nil, fmt.Errorf("unsupported DOCKER_HOST scheme %q", u.Scheme)
	}
	return r, nil
}

// Schedule restarts Authelia after the delay; another change before then moves the restart back.
func (r *Restarter) Schedule() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = true
	r.scheduledAt = time.Now().Add(r.delay)
	if r.timer != nil {
		r.timer.Stop()
	}
	r.timer = time.AfterFunc(r.delay, func() {
		if err := r.RestartNow(); err != nil {
			slog.Error("restarting authelia failed", "error", err)
		}
	})
}

// RestartNow restarts the container and clears a pending restart.
func (r *Restarter) RestartNow() error {
	if r == nil {
		return errors.New("restart is not configured (set AUTHELIA_CONTAINER)")
	}
	r.mu.Lock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.mu.Unlock()

	err := r.restart()

	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.lastError = err.Error()
		return err
	}
	r.pending = false
	r.lastError = ""
	r.lastRestart = time.Now()
	slog.Info("restarted authelia", "container", r.container)
	return nil
}

func (r *Restarter) restart() error {
	endpoint := fmt.Sprintf("%s/containers/%s/restart?t=10", r.base, url.PathEscape(r.container))
	resp, err := r.client.Post(endpoint, "application/json", nil)
	if err != nil {
		return fmt.Errorf("docker API: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("docker API: %s %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}

func (r *Restarter) Status() Status {
	if r == nil {
		return Status{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Status{Enabled: true, Container: r.container, Pending: r.pending, LastError: r.lastError}
	if r.pending && !r.scheduledAt.IsZero() && r.timer != nil {
		t := r.scheduledAt
		s.ScheduledAt = &t
	}
	if !r.lastRestart.IsZero() {
		t := r.lastRestart
		s.LastRestart = &t
	}
	return s
}
