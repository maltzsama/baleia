// Package lookup finds the named things an administration form points at
// (#1257): workspaces, teams, users, agents, engines and saved queries. A form
// keeps an id, so the person picking sees names; the search is paged by keyset
// and the same call resolves ids already stored back to names. The caller checks
// who may ask: every kind is returned in full to whoever it lets in.
package lookup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Kind is a kind of thing a picker can choose.
type Kind string

// The kinds a picker serves.
const (
	KindWorkspace  Kind = "workspace"
	KindTeam       Kind = "team"
	KindUser       Kind = "user"
	KindAgent      Kind = "agent"
	KindEngine     Kind = "engine"
	KindSavedQuery Kind = "saved_query"
)

// Valid reports whether the kind is one of the above.
func (k Kind) Valid() bool {
	switch k {
	case KindWorkspace, KindTeam, KindUser, KindAgent, KindEngine, KindSavedQuery:
		return true
	}
	return false
}

// Limits of a call.
const (
	DefaultLimit = 20
	MaxLimit     = 50
	MaxIDs       = 50
	// MaxQuery bounds the text searched for, in characters as the API says.
	MaxQuery = 128
)

// Row is one thing found. Detail tells similar names apart: the workspace of a
// saved query, a user's e-mail, an engine's kind.
type Row struct {
	ID     string
	Name   string
	Detail string
}

// Query is what the store is asked: a page after (AfterName, AfterID) in name
// order, or exactly the rows of IDs.
type Query struct {
	Kind      Kind
	Text      string
	IDs       []string
	HasAfter  bool
	AfterName string
	AfterID   string
	Limit     int
}

// Store reads the rows; *repo.Repo implements it.
type Store interface {
	LookupRows(ctx context.Context, q Query) ([]Row, error)
}

// InvalidError: a parameter was refused.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Page is a page of results; NextCursor is empty on the last one.
type Page struct {
	Items      []Row
	NextCursor string
}

// Service searches and resolves.
type Service struct{ store Store }

// New builds the service over a store.
func New(store Store) *Service { return &Service{store: store} }

type cursor struct {
	Name string `json:"n"`
	ID   string `json:"i"`
}

func encodeCursor(row Row) string {
	raw, _ := json.Marshal(cursor{Name: row.Name, ID: row.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return cursor{}, &InvalidError{Msg: "invalid cursor"}
	}
	var c cursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return cursor{}, &InvalidError{Msg: "invalid cursor"}
	}
	// The id is compared as an id by the database: a text that is not one is refused here.
	if _, err := uuid.Parse(c.ID); err != nil {
		return cursor{}, &InvalidError{Msg: "invalid cursor"}
	}
	return c, nil
}

// Search returns one page of the kind, in name order, filtered by text that the
// name (or the detail the kind searches) contains, ignoring case.
func (s *Service) Search(ctx context.Context, kind Kind, text, after string, limit int) (Page, error) {
	if !kind.Valid() {
		return Page{}, &InvalidError{Msg: "unknown kind"}
	}
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > MaxQuery {
		return Page{}, &InvalidError{Msg: fmt.Sprintf("q must be at most %d characters", MaxQuery)}
	}
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit < 1 || limit > MaxLimit {
		return Page{}, &InvalidError{Msg: fmt.Sprintf("limit must be between 1 and %d", MaxLimit)}
	}
	q := Query{Kind: kind, Text: text, Limit: limit + 1}
	if after != "" {
		c, err := decodeCursor(after)
		if err != nil {
			return Page{}, err
		}
		q.HasAfter, q.AfterName, q.AfterID = true, c.Name, c.ID
	}
	rows, err := s.store.LookupRows(ctx, q)
	if err != nil {
		return Page{}, fmt.Errorf("lookup %s: %w", kind, err)
	}
	page := Page{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		page.NextCursor = encodeCursor(page.Items[limit-1])
	}
	return page, nil
}

// Resolve returns the rows of the ids that exist. An id that is not among them
// is gone, and the caller says so instead of dropping it.
func (s *Service) Resolve(ctx context.Context, kind Kind, ids []uuid.UUID) ([]Row, error) {
	if !kind.Valid() {
		return nil, &InvalidError{Msg: "unknown kind"}
	}
	if len(ids) == 0 {
		return nil, &InvalidError{Msg: "ids must name at least one id"}
	}
	if len(ids) > MaxIDs {
		return nil, &InvalidError{Msg: fmt.Sprintf("ids must name at most %d ids", MaxIDs)}
	}
	text := make([]string, len(ids))
	for i, id := range ids {
		text[i] = id.String()
	}
	rows, err := s.store.LookupRows(ctx, Query{Kind: kind, IDs: text, Limit: len(ids)})
	if err != nil {
		return nil, fmt.Errorf("lookup %s by id: %w", kind, err)
	}
	return rows, nil
}

// ErrUnsupported is returned by a store that cannot serve a kind.
var ErrUnsupported = errors.New("lookup: kind not supported")
