//go:build sqee2e

// Package sqe_test runs Baleia against a real SQE (make e2e-sqe). It talks to
// Baleia only over its HTTP and WebSocket API, as a browser does.
package sqe_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// baseURL is Baleia's PUBLIC_URL; run.sh forwards it to the cluster.
	baseURL = "http://localhost:18080"
	// keycloakHost is the issuer's host inside the cluster.
	keycloakHost = "keycloak:8443"
)

func env(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s is not set: run the suite with make e2e-sqe", name)
	}
	return v
}

// client is one person's browser.
type client struct {
	t     *testing.T
	http  *http.Client
	token string
}

func newClient(t *testing.T) *client {
	t.Helper()
	ca, err := os.ReadFile(env(t, "SQE_E2E_CA_FILE"))
	if err != nil {
		t.Fatalf("read the CA of the stack: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("the CA file of the stack holds no certificate")
	}
	keycloak := env(t, "SQE_E2E_KEYCLOAK_ADDR")
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr == keycloakHost {
				addr = keycloak
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &client{t: t, http: &http.Client{Jar: jar, Transport: transport, Timeout: time.Minute}}
}

// send does one request and returns the status and the body.
func (c *client) send(req *http.Request) (int, []byte) {
	c.t.Helper()
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	return res.StatusCode, body
}

// call sends JSON to the API and returns the status and the body.
func (c *client) call(method, path string, in any) (int, []byte) {
	c.t.Helper()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			c.t.Fatalf("%s %s: %v", method, path, err)
		}
		body = bytes.NewReader(raw)
	}
	// Cleanups call the API after the test's context ends.
	req, err := http.NewRequestWithContext(context.WithoutCancel(c.t.Context()), method, baseURL+"/api/v1"+path, body)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "baleia")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return c.send(req)
}

// do is call for a request that must succeed; out may be nil.
func (c *client) do(method, path string, in, out any) {
	c.t.Helper()
	status, body := c.call(method, path, in)
	if status < 200 || status > 299 {
		c.t.Fatalf("%s %s: HTTP %d: %s", method, path, status, body)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(body, out); err != nil {
		c.t.Fatalf("%s %s: %v: %s", method, path, err, body)
	}
}

var loginForm = regexp.MustCompile(`action="([^"]+)"`)

// signInWithKeycloak runs the authorization code flow: Baleia redirects to the
// login form, which is posted, and the callback leaves the session cookie.
func (c *client) signInWithKeycloak(providerID, username, password string) {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), http.MethodGet, baseURL+"/api/v1/auth/oidc/"+providerID+"/login", nil)
	if err != nil {
		c.t.Fatalf("sign in: %v", err)
	}
	status, page := c.send(req)
	form := loginForm.FindSubmatch(page)
	if status != http.StatusOK || form == nil {
		c.t.Fatalf("sign in: HTTP %d without a login form: %.300s", status, page)
	}
	values := url.Values{"username": {username}, "password": {password}}
	req, err = http.NewRequestWithContext(c.t.Context(), http.MethodPost, html.UnescapeString(string(form[1])), strings.NewReader(values.Encode()))
	if err != nil {
		c.t.Fatalf("sign in: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("sign in: %v", err)
	}
	_ = res.Body.Close()
	// The callback reports a refused sign-in on the login page.
	if at := res.Request.URL; res.StatusCode != http.StatusOK || at.Path == "/login" {
		c.t.Fatalf("sign in ended at %s: HTTP %d", at.Redacted(), res.StatusCode)
	}
	var session struct{ Token string }
	c.do(http.MethodPost, "/auth/refresh", nil, &session)
	c.token = session.Token
}

type execution struct {
	ID        string
	Status    string
	ErrorCode string `json:"error_code"`
}

func (e execution) terminal() bool {
	return e.Status == "finished" || e.Status == "failed" || e.Status == "cancelled"
}

// submit runs sql on a target of the workspace.
func (c *client) submit(workspaceID, sql string, target map[string]string) execution {
	c.t.Helper()
	var e execution
	c.do(http.MethodPost, "/workspaces/"+workspaceID+"/executions",
		map[string]any{"workspace_id": workspaceID, "sql": sql, "target": target}, &e)
	return e
}

// watch follows an execution over its WebSocket, as the editor does.
func (c *client) watch(workspaceID, executionID string) *watcher {
	c.t.Helper()
	var ticket struct{ Ticket string }
	c.do(http.MethodPost, "/ws-tickets", map[string]string{"execution_id": executionID}, &ticket)
	u := "ws" + strings.TrimPrefix(baseURL, "http") + "/api/v1/ws/workspaces/" + workspaceID +
		"/executions/" + executionID + "?ticket=" + url.QueryEscape(ticket.Ticket)
	conn, res, err := websocket.DefaultDialer.DialContext(c.t.Context(), u, http.Header{"Origin": {baseURL}})
	if res != nil {
		_ = res.Body.Close()
	}
	if err != nil {
		c.t.Fatalf("open the WebSocket: %v", err)
	}
	c.t.Cleanup(func() { _ = conn.Close() })
	return &watcher{c: c, conn: conn, path: "/workspaces/" + workspaceID + "/executions/" + executionID}
}

type watcher struct {
	c    *client
	conn *websocket.Conn
	path string
}

// until reads events until done accepts a status, and fails on a terminal
// status that it does not accept.
func (w *watcher) until(done func(status string) bool) {
	w.c.t.Helper()
	if err := w.conn.SetReadDeadline(time.Now().Add(3 * time.Minute)); err != nil {
		w.c.t.Fatalf("WebSocket: %v", err)
	}
	for {
		var event struct {
			Type      string
			Status    string
			Execution execution
		}
		if err := w.conn.ReadJSON(&event); err != nil {
			w.c.t.Fatalf("read the WebSocket: %v", err)
		}
		status := event.Execution.Status
		if event.Type == "execution_status" {
			status = event.Status
		}
		if status == "" || event.Type == "statement_status" {
			continue
		}
		if done(status) {
			return
		}
		if (execution{Status: status}).terminal() {
			_, detail := w.c.call(http.MethodGet, w.path+"/statements", nil)
			w.c.t.Fatalf("execution ended %s: %s", status, detail)
		}
	}
}

// run runs sql and waits for it to finish.
func (c *client) run(workspaceID, sql string, target map[string]string) execution {
	c.t.Helper()
	e := c.submit(workspaceID, sql, target)
	c.watch(workspaceID, e.ID).until(func(s string) bool { return s == "finished" })
	return e
}

// query runs sql and returns the rows of its first statement.
func (c *client) query(workspaceID, sql string, target map[string]string) []map[string]any {
	c.t.Helper()
	return c.rows(workspaceID, c.run(workspaceID, sql, target).ID, 1)
}

// rows reads the result of one statement of a finished execution.
func (c *client) rows(workspaceID, executionID string, statement int) []map[string]any {
	c.t.Helper()
	status, body := c.call(http.MethodGet, fmt.Sprintf("/workspaces/%s/executions/%s/statements/%d/results?format=jsonl",
		workspaceID, executionID, statement), nil)
	if status != http.StatusOK {
		c.t.Fatalf("results of statement %d: HTTP %d: %s", statement, status, body)
	}
	var rows []map[string]any
	for dec := json.NewDecoder(bytes.NewReader(body)); dec.More(); {
		row := map[string]any{}
		if err := dec.Decode(&row); err != nil {
			c.t.Fatalf("results of statement %d: %v", statement, err)
		}
		rows = append(rows, row)
	}
	return rows
}

// ended waits for an execution to end, however it does.
func (c *client) ended(workspaceID, executionID string) execution {
	c.t.Helper()
	var e execution
	eventually(c.t, "execution "+executionID+" to end", func() bool {
		c.do(http.MethodGet, "/workspaces/"+workspaceID+"/executions/"+executionID, nil, &e)
		return e.terminal()
	})
	return e
}

// outcome runs sql, however it ends, and returns the error code of a failure
// ("" for a success) and what Baleia says of it: the rows of its first
// statement, the refusal, or the statements of a failed run.
func (c *client) outcome(workspaceID, sql string, target map[string]string) (code, said string) {
	c.t.Helper()
	status, body := c.call(http.MethodPost, "/workspaces/"+workspaceID+"/executions",
		map[string]any{"workspace_id": workspaceID, "sql": sql, "target": target})
	if status < 200 || status > 299 {
		var refusal struct{ Code string }
		if err := json.Unmarshal(body, &refusal); err != nil {
			c.t.Fatalf("%q: HTTP %d: %s", sql, status, body)
		}
		return refusal.Code, string(body)
	}
	var e execution
	if err := json.Unmarshal(body, &e); err != nil {
		c.t.Fatalf("%q: %v: %s", sql, err, body)
	}
	if e = c.ended(workspaceID, e.ID); e.Status == "finished" {
		// A CALL or a USE has no result to read.
		status, body = c.call(http.MethodGet, "/workspaces/"+workspaceID+"/executions/"+e.ID+"/statements/1/results?format=jsonl", nil)
		if status != http.StatusOK && status != http.StatusNotFound {
			c.t.Fatalf("results of %q: HTTP %d: %s", sql, status, body)
		}
		if status == http.StatusNotFound {
			return "", ""
		}
		return "", string(body)
	}
	if e.Status != "failed" {
		c.t.Fatalf("%q ended %s", sql, e.Status)
	}
	_, body = c.call(http.MethodGet, "/workspaces/"+workspaceID+"/executions/"+e.ID+"/statements", nil)
	var statements []struct {
		Code string `json:"error_code"`
	}
	if err := json.Unmarshal(body, &statements); err != nil {
		c.t.Fatalf("%q: %v: %s", sql, err, body)
	}
	for _, s := range statements {
		if s.Code != "" {
			return s.Code, string(body)
		}
	}
	return e.ErrorCode, string(body)
}

// eventually polls ok for up to two minutes.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Minute); !ok(); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// metric reads one gauge or counter of SQE's metrics; a series with labels that
// has not counted anything yet is "0".
func metric(t *testing.T, name string) string {
	t.Helper()
	// An SQE that stops answering must fail the suite, not hang it.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+env(t, "SQE_E2E_METRICS_ADDR")+"/metrics", nil)
	if err != nil {
		t.Fatalf("SQE metrics: %v", err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SQE metrics: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("SQE metrics: %v", err)
	}
	return series(t, body, name)
}

// series reads one gauge or counter of a metrics page.
func series(t *testing.T, body []byte, name string) string {
	t.Helper()
	for line := range strings.Lines(string(body)) {
		if value, ok := strings.CutPrefix(line, name+" "); ok {
			return strings.TrimSpace(value)
		}
	}
	if strings.HasSuffix(name, "}") {
		return "0"
	}
	t.Fatalf("SQE has no metric %s: %.200s", name, body)
	return ""
}
