// Package ui reads what the Trino web UI reads, from the coordinator's own
// `/ui/api/*` endpoints (#1336): cluster totals, the node list and each node's
// heap, CPU and memory pool. It logs in as the engine's service account, keeps
// the session cookie in memory and logs in again when the coordinator answers
// 401.
//
// This is the UI's internal API: Trino does not version it, and the login
// path changed between releases. The adapter is written and tested against
// Trino 484 (docs/guides/monitoring.md); every other case, such as a coordinator
// with the UI disabled or with another authentication type, answers
// ErrUnavailable and the caller keeps the data the REST API offers.
package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"time"

	"github.com/maltzsama/baleia/internal/trino"
	"golang.org/x/sync/errgroup"
)

// ErrUnavailable means the coordinator answered but its UI API cannot be used:
// the UI is disabled, it authenticates another way (OAuth2, JWT), or no
// password is configured for the service account. Nothing is wrong with the
// engine; the caller falls back to the REST API.
var ErrUnavailable = errors.New("trino ui api unavailable")

// retryAfterUnavailable is how long a client trusts an "unavailable" answer
// before it asks the coordinator again, so a poller that runs every few
// seconds does not probe a coordinator that has no UI on every pass.
const retryAfterUnavailable = 5 * time.Minute

// maxWorkerStatusCalls bounds the concurrent per-node status requests.
const maxWorkerStatusCalls = 8

// workerStatusTimeout bounds all the node status reads of one call.
const workerStatusTimeout = 10 * time.Second

// Client reads a coordinator's UI API.
type Client struct {
	base     string
	user     string
	password string
	http     *http.Client
	now      func() time.Time

	mu               sync.Mutex // guards the fields below and serializes logins
	loggedIn         bool
	unavailableUntil time.Time
}

// New returns a client for the coordinator at baseURL. hc supplies the
// transport (the Dialer's, with the engine's CA); the client does not use its
// credentials: the UI wants a form login and a cookie, not Basic. The session
// is kept in a cookie jar private to the client, and redirects are not followed
// so the password never leaves for another host.
func New(baseURL, user, password string, hc *http.Client) *Client {
	jar, _ := cookiejar.New(nil) // New never fails without options
	own := *hc
	own.Jar = jar
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		base: strings.TrimRight(baseURL, "/"), user: user, password: password,
		http: &own, now: time.Now,
	}
}

// Stats is /ui/api/stats. The totals are cumulative; a rate is the difference
// between two samples over the time between them.
type Stats struct {
	RunningQueries           int     `json:"runningQueries"`
	BlockedQueries           int     `json:"blockedQueries"`
	QueuedQueries            int     `json:"queuedQueries"`
	ActiveCoordinators       int     `json:"activeCoordinators"`
	ActiveWorkers            int     `json:"activeWorkers"`
	RunningDrivers           int     `json:"runningDrivers"`
	TotalAvailableProcessors int     `json:"totalAvailableProcessors"`
	ReservedMemory           float64 `json:"reservedMemory"`
	TotalInputRows           int64   `json:"totalInputRows"`
	TotalInputBytes          int64   `json:"totalInputBytes"`
	TotalCPUTimeSecs         float64 `json:"totalCpuTimeSecs"`
}

// Pool is a node's memory pool.
type Pool struct {
	MaxBytes      int64 `json:"maxBytes"`
	ReservedBytes int64 `json:"reservedBytes"`
	FreeBytes     int64 `json:"freeBytes"`
}

// Status is /ui/api/worker/{nodeId}/status.
type Status struct {
	Uptime         time.Duration
	Processors     int
	ProcessCPULoad float64
	SystemCPULoad  float64
	HeapUsed       int64
	HeapAvailable  int64
	NonHeapUsed    int64
	Pool           Pool
}

// Worker is one node of /ui/api/worker, with its status when the status call
// worked; a node whose status failed is still listed, with Status nil.
type Worker struct {
	NodeID      string  `json:"nodeId"`
	NodeIP      string  `json:"nodeIp"`
	NodeVersion string  `json:"nodeVersion"`
	Coordinator bool    `json:"coordinator"`
	State       string  `json:"state"`
	Status      *Status `json:"-"`
}

// errNotFound is a 404 from an endpoint. On the cluster endpoints it means the
// coordinator has no UI API; on a node's status it only means the node left.
var errNotFound = errors.New("not found")

// getCluster reads one of the cluster endpoints, whose absence means the
// coordinator has no usable UI API.
func (c *Client) getCluster(ctx context.Context, path string, out any) error {
	err := c.get(ctx, path, out)
	if errors.Is(err, errNotFound) {
		c.markUnavailable()
		return fmt.Errorf("%w: %s answered 404", ErrUnavailable, path)
	}
	return err
}

// Stats reads the cluster totals.
func (c *Client) Stats(ctx context.Context) (*Stats, error) {
	var out Stats
	if err := c.getCluster(ctx, "/ui/api/stats", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Workers lists the nodes and reads each one's status.
func (c *Client) Workers(ctx context.Context) ([]Worker, error) {
	var nodes []Worker
	if err := c.getCluster(ctx, "/ui/api/worker", &nodes); err != nil {
		return nil, err
	}
	// A node that does not answer must not hold the whole poll: its status read
	// is cut short and the node stays listed without one.
	ctx, cancel := context.WithTimeout(ctx, workerStatusTimeout)
	defer cancel()
	var g errgroup.Group
	g.SetLimit(maxWorkerStatusCalls)
	for i := range nodes {
		g.Go(func() error {
			// A node whose status cannot be read stays listed without one: a
			// worker that is shutting down must not blank the whole table.
			nodes[i].Status = c.status(ctx, nodes[i].NodeID)
			return nil
		})
	}
	_ = g.Wait() // every goroutine returns nil
	return nodes, nil
}

// statusBody is the part of a node status the adapter reads.
type statusBody struct {
	Uptime         string  `json:"uptime"`
	Processors     int     `json:"processors"`
	ProcessCPULoad float64 `json:"processCpuLoad"`
	SystemCPULoad  float64 `json:"systemCpuLoad"`
	HeapUsed       int64   `json:"heapUsed"`
	HeapAvailable  int64   `json:"heapAvailable"`
	NonHeapUsed    int64   `json:"nonHeapUsed"`
	MemoryInfo     struct {
		Pool Pool `json:"pool"`
	} `json:"memoryInfo"`
}

func (c *Client) status(ctx context.Context, nodeID string) *Status {
	var body statusBody
	// The node id is a path segment: escape it so an odd id cannot reach
	// another endpoint.
	if err := c.get(ctx, "/ui/api/worker/"+pathEscape(nodeID)+"/status", &body); err != nil {
		return nil
	}
	uptime, _ := trino.ParseDuration(body.Uptime)
	return &Status{
		Uptime: uptime, Processors: body.Processors,
		ProcessCPULoad: body.ProcessCPULoad, SystemCPULoad: body.SystemCPULoad,
		HeapUsed: body.HeapUsed, HeapAvailable: body.HeapAvailable, NonHeapUsed: body.NonHeapUsed,
		Pool: body.MemoryInfo.Pool,
	}
}

func pathEscape(s string) string {
	var b strings.Builder
	for _, r := range []byte(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteByte(r)
		default:
			fmt.Fprintf(&b, "%%%02X", r)
		}
	}
	return b.String()
}

// get reads path into out, logging in first when there is no session and once
// more when the coordinator answers 401.
func (c *Client) get(ctx context.Context, path string, out any) error {
	if err := c.ensureSession(ctx); err != nil {
		return err
	}
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized {
		// The session expired, or the coordinator restarted with another secret.
		c.forgetSession()
		if err := c.ensureSession(ctx); err != nil {
			return err
		}
		if status, body, err = c.do(ctx, http.MethodGet, path, nil); err != nil {
			return err
		}
	}
	switch {
	case status == http.StatusNotFound:
		return errNotFound
	case status != http.StatusOK:
		return &trino.TransportError{Status: status}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &trino.TransportError{Err: fmt.Errorf("decode %s: %w", path, err)}
	}
	return nil
}

func (c *Client) forgetSession() {
	c.mu.Lock()
	c.loggedIn = false
	c.mu.Unlock()
}

func (c *Client) markUnavailable() {
	c.mu.Lock()
	c.loggedIn = false
	c.unavailableUntil = c.now().Add(retryAfterUnavailable)
	c.mu.Unlock()
}

// ensureSession logs in unless it has a session. It answers ErrUnavailable,
// without a request, while a recent probe found no usable UI API.
func (c *Client) ensureSession(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loggedIn {
		return nil
	}
	if c.now().Before(c.unavailableUntil) {
		return ErrUnavailable
	}
	status, body, err := c.do(ctx, http.MethodGet, "/ui/auth/info", nil)
	if err != nil {
		return err
	}
	var info struct {
		AuthType        string `json:"authType"`
		PasswordAllowed bool   `json:"passwordAllowed"`
		Authenticated   bool   `json:"authenticated"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &info) != nil {
		c.unavailableUntil = c.now().Add(retryAfterUnavailable)
		return fmt.Errorf("%w: /ui/auth/info answered %d", ErrUnavailable, status)
	}
	if info.Authenticated {
		// A coordinator that needs no login, such as one without authentication.
		c.loggedIn = true
		return nil
	}
	if info.AuthType != "form" {
		c.unavailableUntil = c.now().Add(retryAfterUnavailable)
		return fmt.Errorf("%w: the UI uses %q authentication", ErrUnavailable, info.AuthType)
	}
	if info.PasswordAllowed && c.password == "" {
		// The form wants a password and the service account has none.
		c.unavailableUntil = c.now().Add(retryAfterUnavailable)
		return fmt.Errorf("%w: no password for the service account", ErrUnavailable)
	}
	// Without password authentication (Trino's insecure login) the form takes a
	// user name only.
	login := map[string]string{"username": c.user}
	if info.PasswordAllowed {
		login["password"] = c.password
	}
	payload, _ := json.Marshal(login)
	status, _, err = c.do(ctx, http.MethodPost, "/ui/auth/login", payload)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent && status != http.StatusOK {
		c.unavailableUntil = c.now().Add(retryAfterUnavailable)
		return fmt.Errorf("%w: the service account could not log in to the UI (HTTP %d)", ErrUnavailable, status)
	}
	c.loggedIn = true
	return nil
}

// maxBody bounds what one answer may hold: the node list of a large cluster is
// far under it.
const maxBody = 8 << 20

func (c *Client) do(ctx context.Context, method, path string, payload []byte) (int, []byte, error) {
	if c.base == "" {
		return 0, nil, &trino.TransportError{Err: trino.ErrNotConfigured}
	}
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, &trino.TransportError{Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, nil, &trino.TransportError{Err: err}
	}
	return resp.StatusCode, data, nil
}
