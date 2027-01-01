// Package icebergrest is the Iceberg REST catalog client shared by the
// providers that serve that API (Polaris, Nessie, generic REST). It is not a
// provider itself.
package icebergrest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maltzsama/baleia/internal/connections"
)

// Auth selects how requests authenticate. Token wins over client credentials;
// with neither, requests are anonymous.
type Auth struct {
	Token        string
	ClientID     string
	ClientSecret string
	// TokenURI is the OAuth2 token endpoint; default <base>/v1/oauth/tokens.
	TokenURI string
	Scope    string
}

// Client talks to one Iceberg REST endpoint.
type Client struct {
	base    string
	auth    Auth
	headers map[string]string
	http    *http.Client

	mu       sync.Mutex
	token    string
	expiry   time.Time
	prefixes map[string]string
}

// New returns a client for the REST base URI (the one /v1/config is under).
// Extra headers are sent on every request (e.g. Polaris-Realm).
func New(base string, auth Auth, headers map[string]string, httpClient *http.Client) *Client {
	return &Client{
		base:     strings.TrimRight(base, "/"),
		auth:     auth,
		headers:  headers,
		http:     httpClient,
		prefixes: map[string]string{},
	}
}

// StatusError is a non-2xx answer. It carries the status only: response
// bodies can echo identifiers and are not forwarded (docs/adr/0008).
type StatusError struct {
	Op     string
	Status int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("iceberg rest %s failed (%d)", e.Op, e.Status)
}

func (c *Client) bearer(ctx context.Context) (string, error) {
	tok, _, err := c.Bearer(ctx)
	return tok, err
}

// Bearer is the token requests authenticate with and when Baleia stops
// reusing it: the static token (no expiry), a client-credentials token
// fetched and cached until shortly before it expires, or "" when anonymous.
func (c *Client) Bearer(ctx context.Context) (string, time.Time, error) {
	if c.auth.Token != "" {
		return c.auth.Token, time.Time{}, nil
	}
	if c.auth.ClientID == "" {
		return "", time.Time{}, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expiry) {
		return c.token, c.expiry, nil
	}

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", c.auth.ClientID)
	form.Set("client_secret", c.auth.ClientSecret)
	if c.auth.Scope != "" {
		form.Set("scope", c.auth.Scope)
	}
	tokenURI := c.auth.TokenURI
	if tokenURI == "" {
		tokenURI = c.base + "/v1/oauth/tokens"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("iceberg rest auth: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, &StatusError{Op: "auth", Status: resp.StatusCode}
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", time.Time{}, fmt.Errorf("iceberg rest auth: decode: %w", err)
	}
	// Reuse a token until 30 s before it expires; a token shorter-lived than
	// that is reused for half its life. No stated lifetime: one minute.
	life := time.Duration(out.ExpiresIn) * time.Second
	ttl := life - 30*time.Second
	switch {
	case life <= 0:
		ttl = time.Minute
	case ttl <= 0:
		ttl = life / 2
	}
	c.token, c.expiry = out.AccessToken, time.Now().Add(ttl)
	return c.token, c.expiry, nil
}

// Get sends an authenticated GET to base+path and decodes the JSON answer.
func (c *Client) Get(ctx context.Context, op, path string, query url.Values, out any) error {
	_, _, err := c.get(ctx, op, path, query, nil, out)
	return err
}

// get is Get with extra request headers; it returns the answer's status and
// headers. A 304 Not Modified is not an error and decodes nothing.
func (c *Client) get(ctx context.Context, op, path string, query url.Values, extra http.Header, out any) (int, http.Header, error) {
	tok, err := c.bearer(ctx)
	if err != nil {
		return 0, nil, beforeRequest{err}
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	for k, v := range extra {
		req.Header[k] = v
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, resp.Header, fmt.Errorf("%w: %s", connections.ErrNotFound, op)
	}
	if resp.StatusCode == http.StatusNotModified {
		return resp.StatusCode, resp.Header, nil
	}
	if resp.StatusCode >= 300 {
		return resp.StatusCode, resp.Header, &StatusError{Op: op, Status: resp.StatusCode}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, resp.Header, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return resp.StatusCode, resp.Header, fmt.Errorf("iceberg rest %s: decode: %w", op, err)
	}
	return resp.StatusCode, resp.Header, nil
}

// post sends an authenticated POST to base+path with the JSON body, decoding
// the JSON answer into out (nil decodes nothing). A 404 wraps connections.ErrNotFound; any
// other non-2xx answer is a StatusError. It is the write twin of get.
func (c *Client) post(ctx context.Context, op, path string, body any, out any) error {
	tok, err := c.bearer(ctx)
	if err != nil {
		return beforeRequest{err}
	}
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s", connections.ErrNotFound, op)
	}
	if resp.StatusCode >= 300 {
		return &StatusError{Op: op, Status: resp.StatusCode}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("iceberg rest %s: decode: %w", op, err)
	}
	return nil
}

// Config calls /v1/config for a warehouse ("" = server default) and returns
// the effective properties: overrides win over defaults. It is the
// reachability and credential check of every Iceberg REST provider.
func (c *Client) Config(ctx context.Context, warehouse string) (map[string]string, error) {
	q := url.Values{}
	if warehouse != "" {
		q.Set("warehouse", warehouse)
	}
	var out struct {
		Defaults  map[string]string `json:"defaults"`
		Overrides map[string]string `json:"overrides"`
	}
	if err := c.Get(ctx, "config", "/v1/config", q, &out); err != nil {
		return nil, err
	}
	props := make(map[string]string, len(out.Defaults)+len(out.Overrides))
	for k, v := range out.Defaults {
		props[k] = v
	}
	for k, v := range out.Overrides {
		props[k] = v
	}
	return props, nil
}

// prefix returns the path prefix the server assigns to a warehouse.
func (c *Client) prefix(ctx context.Context, warehouse string) (string, error) {
	c.mu.Lock()
	p, ok := c.prefixes[warehouse]
	c.mu.Unlock()
	if ok {
		return p, nil
	}
	props, err := c.Config(ctx, warehouse)
	if err != nil {
		return "", err
	}
	p = props["prefix"]
	c.mu.Lock()
	c.prefixes[warehouse] = p
	c.mu.Unlock()
	return p, nil
}

func (c *Client) root(ctx context.Context, warehouse string) (string, error) {
	p, err := c.prefix(ctx, warehouse)
	if err != nil {
		return "", err
	}
	if p == "" {
		return "/v1", nil
	}
	// The server sends the prefix ready for the path (Nessie: "main%7Cwarehouse");
	// escaping it again would double-encode it.
	return "/v1/" + p, nil
}

// encodeNamespace joins levels with the unit separator, as the spec requires.
func encodeNamespace(ns connections.Namespace) string {
	return url.PathEscape(strings.Join(ns, "\x1f"))
}

// Reader returns a MetadataReader over a fixed catalog list. warehouseOf maps
// a catalog name to the warehouse sent to the server.
func (c *Client) Reader(catalogs []connections.CatalogRef, warehouseOf func(catalog string) string) connections.MetadataReader {
	return &reader{c: c, catalogs: catalogs, warehouseOf: warehouseOf}
}

type reader struct {
	c           *Client
	catalogs    []connections.CatalogRef
	warehouseOf func(string) string
	// ListCatalogs overrides the static list when set (Polaris lists them
	// through its management API).
	listCatalogs func(context.Context) ([]connections.CatalogRef, error)
	// unsupportedOn400 reports a 400 on a table load as
	// connections.ErrTableUnsupported. Unity answers 400 for a Delta table
	// without Iceberg metadata; the answer's body is never read (ADR 0008).
	unsupportedOn400 bool
	// classify marks the tables of a namespace the server lists but cannot
	// serve; nil means it does not.
	classify Classifier
}

// Classifier names the tables of one namespace that the server lists but cannot
// serve over Iceberg REST, by table name. It is best effort: a table it misses
// is caught when it is loaded.
type Classifier func(ctx context.Context, catalog string, ns connections.Namespace) (map[string]connections.Unsupported, error)

// ReaderSkippingUnsupported is ReaderWithCatalogs for a server that answers a
// table it cannot serve over Iceberg REST with 400: LoadTable then returns
// connections.ErrTableUnsupported, so a walk can skip that table.
//
// classify, when not nil, marks the tables the server lists but cannot serve, so
// a walk can show them without loading them.
func (c *Client) ReaderSkippingUnsupported(list func(context.Context) ([]connections.CatalogRef, error), warehouseOf func(string) string, classify Classifier) connections.MetadataReader {
	return &reader{c: c, listCatalogs: list, warehouseOf: warehouseOf, unsupportedOn400: true, classify: classify}
}

// ReaderWithCatalogs is Reader with a dynamic catalog list.
func (c *Client) ReaderWithCatalogs(list func(context.Context) ([]connections.CatalogRef, error), warehouseOf func(string) string) connections.MetadataReader {
	return &reader{c: c, listCatalogs: list, warehouseOf: warehouseOf}
}

func (r *reader) ListCatalogs(ctx context.Context) ([]connections.CatalogRef, error) {
	if r.listCatalogs != nil {
		return r.listCatalogs(ctx)
	}
	return r.catalogs, nil
}

func (r *reader) ListNamespaces(ctx context.Context, catalog string, parent connections.Namespace) ([]connections.Namespace, error) {
	root, err := r.c.root(ctx, r.warehouseOf(catalog))
	if err != nil {
		return nil, err
	}
	var all []connections.Namespace
	token := ""
	for {
		q := url.Values{}
		if len(parent) > 0 {
			q.Set("parent", strings.Join(parent, "\x1f"))
		}
		if token != "" {
			q.Set("pageToken", token)
		}
		var out struct {
			Namespaces    [][]string `json:"namespaces"`
			NextPageToken string     `json:"next-page-token"`
		}
		if err := r.c.Get(ctx, "list namespaces", root+"/namespaces", q, &out); err != nil {
			return nil, err
		}
		for _, ns := range out.Namespaces {
			all = append(all, ns)
		}
		if out.NextPageToken == "" || out.NextPageToken == token {
			return all, nil
		}
		token = out.NextPageToken
	}
}

func (r *reader) ListTables(ctx context.Context, catalog string, ns connections.Namespace, pageToken string) ([]connections.TableRef, string, error) {
	root, err := r.c.root(ctx, r.warehouseOf(catalog))
	if err != nil {
		return nil, "", err
	}
	q := url.Values{}
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	var out struct {
		Identifiers []struct {
			Namespace []string `json:"namespace"`
			Name      string   `json:"name"`
		} `json:"identifiers"`
		NextPageToken string `json:"next-page-token"`
	}
	if err := r.c.Get(ctx, "list tables", root+"/namespaces/"+encodeNamespace(ns)+"/tables", q, &out); err != nil {
		return nil, "", err
	}
	var unsupported map[string]connections.Unsupported
	if r.classify != nil {
		// Best effort: a failed classification leaves the tables to be caught
		// when they are loaded.
		if m, err := r.classify(ctx, catalog, ns); err == nil {
			unsupported = m
		}
	}
	tables := make([]connections.TableRef, 0, len(out.Identifiers))
	for _, id := range out.Identifiers {
		tables = append(tables, connections.TableRef{
			Catalog: catalog, Namespace: id.Namespace, Name: id.Name, Type: "TABLE", Unsupported: unsupported[id.Name],
		})
	}
	return tables, out.NextPageToken, nil
}

// trinoRunAsOwner is the view property Trino's Iceberg REST catalog writes the
// owner of a SECURITY DEFINER view into (AbstractTrinoCatalog
// ICEBERG_VIEW_RUN_AS_OWNER, Trino 484); an INVOKER view has none.
const trinoRunAsOwner = "trino.run-as-owner"

// ListViews returns the names of a namespace's views. A server without the
// view endpoints (501) or a namespace that is gone (404) has none; either
// answer on a later page is an error, since views on the pages not read
// would go unchecked.
func (r *reader) ListViews(ctx context.Context, catalog string, ns connections.Namespace) ([]string, error) {
	root, err := r.c.root(ctx, r.warehouseOf(catalog))
	if err != nil {
		return nil, err
	}
	var names []string
	token := ""
	for {
		q := url.Values{}
		if token != "" {
			q.Set("pageToken", token)
		}
		var out struct {
			Identifiers []struct {
				Name string `json:"name"`
			} `json:"identifiers"`
			NextPageToken string `json:"next-page-token"`
		}
		err := r.c.Get(ctx, "list views", root+"/namespaces/"+encodeNamespace(ns)+"/views", q, &out)
		var status *StatusError
		if token == "" && (errors.Is(err, connections.ErrNotFound) || (errors.As(err, &status) && status.Status == http.StatusNotImplemented)) {
			return nil, nil
		}
		if errors.As(err, &status) && slices.Contains([]int{http.StatusBadRequest, http.StatusForbidden, http.StatusMethodNotAllowed}, status.Status) {
			err = fmt.Errorf("%w: %w", connections.ErrViewsUnlisted, err)
		}
		if err != nil {
			return nil, err
		}
		for _, id := range out.Identifiers {
			names = append(names, id.Name)
		}
		if out.NextPageToken == "" || out.NextPageToken == token {
			return names, nil
		}
		token = out.NextPageToken
	}
}

type viewMetadata struct {
	CurrentVersionID int64             `json:"current-version-id"`
	Properties       map[string]string `json:"properties"`
	Schemas          []schema          `json:"schemas"`
	Versions         []struct {
		VersionID       int64 `json:"version-id"`
		SchemaID        int   `json:"schema-id"`
		Representations []struct {
			Type    string `json:"type"`
			SQL     string `json:"sql"`
			Dialect string `json:"dialect"`
		} `json:"representations"`
		DefaultCatalog   string   `json:"default-catalog"`
		DefaultNamespace []string `json:"default-namespace"`
	} `json:"versions"`
}

type viewResult struct {
	MetadataLocation string       `json:"metadata-location"`
	Metadata         viewMetadata `json:"metadata"`
}

func (r *reader) loadView(ctx context.Context, catalog string, ns connections.Namespace, name string) (viewResult, error) {
	var out viewResult
	root, err := r.c.root(ctx, r.warehouseOf(catalog))
	if err != nil {
		return out, beforeRequest{err}
	}
	path := root + "/namespaces/" + encodeNamespace(ns) + "/views/" + url.PathEscape(name)
	err = r.c.Get(ctx, "load view", path, nil, &out)
	return out, err
}

// LoadView returns a view's current Trino SQL, its default catalog and
// namespace, and its owner when it is a SECURITY DEFINER view.
func (r *reader) LoadView(ctx context.Context, catalog string, ns connections.Namespace, name string) (connections.View, error) {
	out, err := r.loadView(ctx, catalog, ns, name)
	if err != nil {
		return connections.View{}, err
	}
	view := connections.View{Namespace: ns, Name: name, Owner: out.Metadata.Properties[trinoRunAsOwner]}
	otherDialects := false // every representation is SQL that names another dialect
	for _, v := range out.Metadata.Versions {
		if v.VersionID != out.Metadata.CurrentVersionID {
			continue
		}
		view.DefaultCatalog, view.DefaultSchema = v.DefaultCatalog, v.DefaultNamespace
		otherDialects = len(v.Representations) > 0
		for _, rep := range v.Representations {
			trino := strings.EqualFold(rep.Dialect, "trino")
			if rep.Type == "sql" && trino {
				view.SQL = rep.SQL
			}
			if rep.Type != "sql" || rep.Dialect == "" || trino {
				otherDialects = false
			}
		}
	}
	if otherDialects {
		return connections.View{}, fmt.Errorf("%w: view %s", connections.ErrViewOtherDialect, name)
	}
	if view.SQL == "" {
		return connections.View{}, fmt.Errorf("view %s has no Trino SQL in its current version", name)
	}
	return view, nil
}

// LoadViewMeta returns the columns of the current version's schema.
func (r *reader) LoadViewMeta(ctx context.Context, t connections.TableRef) (*connections.TableMeta, error) {
	out, err := r.loadView(ctx, t.Catalog, t.Namespace, t.Name)
	if err != nil {
		var status *StatusError
		switch {
		case !badAnswer(err):
			return nil, err
		case errors.As(err, &status) && status.Status == http.StatusInternalServerError:
			return nil, fmt.Errorf("%w: %w", connections.ErrViewFailed, err)
		}
		return nil, fmt.Errorf("%w: %w", connections.ErrTableUnsupported, err)
	}
	m := out.Metadata
	for _, v := range m.Versions {
		if v.VersionID != m.CurrentVersionID {
			continue
		}
		cols, ok := columnsOf(m.Schemas, v.SchemaID)
		if !ok {
			break
		}
		return &connections.TableMeta{
			Ref: t, Columns: cols, Comment: m.Properties["comment"], Format: "iceberg",
			Properties: map[string]string{"metadata_location": out.MetadataLocation},
		}, nil
	}
	return nil, fmt.Errorf("%w: view %s has no schema of its current version", connections.ErrTableUnsupported, t.Name)
}

// beforeRequest is a failure to get what a request needs, such as a token. It
// says nothing about the object the request would have asked for.
type beforeRequest struct{ error }

func (e beforeRequest) Unwrap() error { return e.error }

// badAnswer reports an answer that is about the object asked for. A server that
// is unreachable, overloaded or refusing the credentials is not one, and a
// missing object is connections.ErrNotFound already.
func badAnswer(err error) bool {
	if errors.As(err, new(beforeRequest)) {
		return false
	}
	var status *StatusError
	if errors.As(err, &status) {
		return !slices.Contains([]int{
			http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		}, status.Status)
	}
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	return errors.As(err, &syntax) || errors.As(err, &typ)
}

type schema struct {
	SchemaID int `json:"schema-id"`
	Fields   []struct {
		ID       int             `json:"id"`
		Name     string          `json:"name"`
		Type     json.RawMessage `json:"type"`
		Required bool            `json:"required"`
		Doc      string          `json:"doc"`
	} `json:"fields"`
}

// columnsOf returns the columns of the schema with id; false when there is none.
func columnsOf(schemas []schema, id int) ([]connections.Column, bool) {
	for _, s := range schemas {
		if s.SchemaID != id {
			continue
		}
		var cols []connections.Column
		for i, f := range s.Fields {
			cols = append(cols, connections.Column{
				Name:       f.Name,
				NativeType: typeName(f.Type),
				Nullable:   !f.Required,
				Comment:    f.Doc,
				Position:   i + 1,
				ID:         int64(f.ID),
			})
		}
		return cols, true
	}
	return nil, false
}

type tableMetadata struct {
	FormatVersion   int               `json:"format-version"`
	TableUUID       string            `json:"table-uuid"`
	Location        string            `json:"location"`
	CurrentSchemaID int               `json:"current-schema-id"`
	CurrentSnapshot *int64            `json:"current-snapshot-id"`
	Properties      map[string]string `json:"properties"`
	Schemas         []schema          `json:"schemas"`
	Snapshots       []struct {
		SnapshotID       int64             `json:"snapshot-id"`
		ParentSnapshotID *int64            `json:"parent-snapshot-id"`
		TimestampMs      int64             `json:"timestamp-ms"`
		Summary          map[string]string `json:"summary"`
	} `json:"snapshots"`
}

func (r *reader) LoadTable(ctx context.Context, t connections.TableRef) (*connections.TableMeta, error) {
	meta, _, err := r.LoadTableIfChanged(ctx, t, "")
	return meta, err
}

// LoadTableIfChanged sends If-None-Match with etag: a server that keeps the
// table's ETag (Polaris) answers 304 for an unchanged table, which loads
// nothing. Servers without ETags always answer with the table.
func (r *reader) LoadTableIfChanged(ctx context.Context, t connections.TableRef, etag string) (*connections.TableMeta, string, error) {
	root, err := r.c.root(ctx, r.warehouseOf(t.Catalog))
	if err != nil {
		return nil, "", err
	}
	var out struct {
		MetadataLocation string        `json:"metadata-location"`
		Metadata         tableMetadata `json:"metadata"`
	}
	var extra http.Header
	if etag != "" {
		extra = http.Header{"If-None-Match": {etag}}
	}
	path := root + "/namespaces/" + encodeNamespace(t.Namespace) + "/tables/" + url.PathEscape(t.Name)
	status, hdr, err := r.c.get(ctx, "load table", path, nil, extra, &out)
	if err != nil {
		var se *StatusError
		if r.unsupportedOn400 && errors.As(err, &se) && se.Status == http.StatusBadRequest {
			return nil, "", fmt.Errorf("%w: %w", connections.ErrTableUnsupported, err)
		}
		return nil, "", err
	}
	if status == http.StatusNotModified {
		return nil, etag, nil
	}
	return toTableMeta(t, out.MetadataLocation, out.Metadata), hdr.Get("ETag"), nil
}

func toTableMeta(t connections.TableRef, metadataLocation string, m tableMetadata) *connections.TableMeta {
	// A catalog may report "no snapshot" as -1 rather than absent; normalize it
	// to nil so a write asserts a null snapshot instead of -1.
	var currentSnapshot *int64
	if m.CurrentSnapshot != nil && *m.CurrentSnapshot >= 0 {
		currentSnapshot = m.CurrentSnapshot
	}
	meta := &connections.TableMeta{
		Ref:               t,
		Format:            "iceberg",
		TableProperties:   m.Properties,
		FormatVersion:     m.FormatVersion,
		CurrentSchemaID:   m.CurrentSchemaID,
		CurrentSnapshotID: currentSnapshot,
		Properties: map[string]string{
			"location": m.Location, "table_uuid": m.TableUUID, "format_version": fmt.Sprint(m.FormatVersion),
			// It changes on every commit: the metadata sync's change detector.
			"metadata_location": metadataLocation,
		},
	}
	if meta.Ref.Type == "" {
		meta.Ref.Type = "TABLE"
	}
	if m.CurrentSnapshot != nil {
		meta.Properties["current_snapshot_id"] = fmt.Sprint(*m.CurrentSnapshot)
	}
	meta.Comment = m.Properties["comment"]
	meta.Columns, _ = columnsOf(m.Schemas, m.CurrentSchemaID)
	for _, s := range m.Snapshots {
		meta.Snapshots = append(meta.Snapshots, connections.Snapshot{
			ID:          s.SnapshotID,
			ParentID:    s.ParentSnapshotID,
			TimestampMs: s.TimestampMs,
			Operation:   s.Summary["operation"],
			Summary:     s.Summary,
		})
	}
	return meta
}

// typeName renders an Iceberg type. Primitives are JSON strings; nested
// types are objects rendered as list<T>, map<K, V> and
// struct<name: T, ...> (what internal/metadata/typemap parses).
func typeName(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj struct {
		Type    string          `json:"type"`
		Element json.RawMessage `json:"element"`
		Key     json.RawMessage `json:"key"`
		Value   json.RawMessage `json:"value"`
		Fields  []struct {
			Name string          `json:"name"`
			Type json.RawMessage `json:"type"`
		} `json:"fields"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return string(raw)
	}
	switch obj.Type {
	case "list":
		return "list<" + typeName(obj.Element) + ">"
	case "map":
		return "map<" + typeName(obj.Key) + ", " + typeName(obj.Value) + ">"
	case "struct":
		parts := make([]string, len(obj.Fields))
		for i, f := range obj.Fields {
			parts[i] = f.Name + ": " + typeName(f.Type)
		}
		return "struct<" + strings.Join(parts, ", ") + ">"
	case "":
		return string(raw)
	}
	return obj.Type
}

func (r *reader) Close() error { return nil }
