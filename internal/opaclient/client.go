// Package opaclient is the client of the OPA validator service and its request
// and response types. It imports no OPA library, so the API and the worker
// never link OPA; only the validator service does (ADR 0034).
package opaclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Error is one Rego parse, compile or shape error, with its position when OPA
// reported one.
type Error struct {
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// CheckRequest is a catalog's Rego and its tests, with the package the policy
// must declare.
type CheckRequest struct {
	Package string `json:"package"`
	Policy  string `json:"policy"`
	Tests   string `json:"tests,omitempty"`
}

// CheckResponse is the result of the strict check; Errors is empty when ok.
// HasAllow reports whether the policy defines an allow rule (an undefined
// allow then denies).
type CheckResponse struct {
	Package  string  `json:"package"`
	Errors   []Error `json:"errors"`
	HasAllow bool    `json:"has_allow"`
}

// TestRequest is the policy and test files whose tests are run.
type TestRequest struct {
	Policy string `json:"policy"`
	Tests  string `json:"tests"`
}

// TestResult is one OPA test case.
type TestResult struct {
	Package string `json:"package,omitempty"`
	Name    string `json:"name"`
	Pass    bool   `json:"pass"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Error   string `json:"error,omitempty"`
	Skipped bool   `json:"skipped,omitempty"`
}

// TestResponse is every test result; Errors holds compile errors before any
// test could run.
type TestResponse struct {
	Results []TestResult `json:"results"`
	Errors  []Error      `json:"errors"`
}

// EvalRequest evaluates a catalog's Rego for one Trino input with the data it
// can read: tags and the bundle's subjects.
type EvalRequest struct {
	Package string          `json:"package"`
	Policy  string          `json:"policy"`
	Data    json.RawMessage `json:"data,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
}

// RowFilter is one Trino rowFilters entry.
type RowFilter struct {
	Expression string `json:"expression"`
}

// ColumnMask is the Trino columnMask answer.
type ColumnMask struct {
	Expression string `json:"expression"`
}

// EvalResponse is what the catalog's Rego answers for the input. Allow is nil
// when the policy does not define it (Baleia's own allow still applies).
type EvalResponse struct {
	Allow      *bool       `json:"allow,omitempty"`
	RowFilters []RowFilter `json:"rowFilters"`
	ColumnMask *ColumnMask `json:"columnMask,omitempty"`
	Errors     []Error     `json:"errors"`
}

// Client talks to the OPA validator service from the worker.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Timeout time.Duration
}

// NewClient builds a client of the OPA validator service at baseURL.
func NewClient(baseURL string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Timeout: 30 * time.Second}
}

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 30 * time.Second
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	if c.BaseURL == "" {
		return fmt.Errorf("the OPA validator service is not configured (BALEIA_OPA_VALIDATOR_URL)")
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode %s request: %w", path, err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("call the OPA validator service: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusGatewayTimeout {
			return fmt.Errorf("the OPA validator service timed out: %s: %w", strings.TrimSpace(string(msg)), context.DeadlineExceeded)
		}
		return fmt.Errorf("the OPA validator service answered HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode %s response: %w", path, err)
	}
	return nil
}

// Check runs the strict check over the policy and its tests.
func (c *Client) Check(ctx context.Context, req CheckRequest) (CheckResponse, error) {
	var out CheckResponse
	err := c.post(ctx, "/check", req, &out)
	return out, err
}

// Test runs the tests written next to the policy.
func (c *Client) Test(ctx context.Context, req TestRequest) (TestResponse, error) {
	var out TestResponse
	err := c.post(ctx, "/test", req, &out)
	return out, err
}

// Eval evaluates the policy for one input with the data it can read.
func (c *Client) Eval(ctx context.Context, req EvalRequest) (EvalResponse, error) {
	var out EvalResponse
	err := c.post(ctx, "/eval", req, &out)
	return out, err
}
