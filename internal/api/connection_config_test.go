package api

import (
	"errors"
	"slices"
	"testing"
)

func TestIsDestinationKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		key  string
		want bool
	}{
		{"url", true},
		{"host", true},
		{"port", true},
		{"storage.endpoint", true},
		{"metastore_uri", true},
		{"bootstrap_servers", true},
		{"db_port", true},
		{"client_id", false},
		{"realm", false},
		{"database", false},
		{"username", false},
		{"warehouse", false},
		{"export", false},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()
			if got := isDestinationKey(tt.key); got != tt.want {
				t.Fatalf("isDestinationKey(%q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

// TestDraftConfig pins the rule of a test of unsaved changes (#1259): a
// stored secret is combined with the draft, except that it never follows the
// connection to a new destination.
func TestDraftConfig(t *testing.T) {
	t.Parallel()
	kr := testKeyring(t)
	conn := storedPolaris(t, kr)
	h := createHandlers(t, &updateConnQuerier{conn: conn}, kr).CatalogHandlers

	str := func(s string) *string { return &s }
	tests := []struct {
		name        string
		body        UpdateCatalogConnectionRequest
		wantSecret  string
		wantMissing []string
	}{
		{
			name:       "a non-destination edit keeps the stored secret",
			body:       UpdateCatalogConnectionRequest{Config: &map[string]string{"realm": "OTHER"}},
			wantSecret: "old-s3cr3t",
		},
		{
			name:       "a replaced secret wins",
			body:       UpdateCatalogConnectionRequest{Credentials: anyMap("client_secret", "n3w")},
			wantSecret: "n3w",
		},
		{
			name:        "a new destination without the secret is refused",
			body:        UpdateCatalogConnectionRequest{Config: &map[string]string{"url": "http://elsewhere:8181"}},
			wantMissing: []string{"client_secret"},
		},
		{
			name:        "a new destination through the url field is refused too",
			body:        UpdateCatalogConnectionRequest{Url: str("http://elsewhere:8181")},
			wantMissing: []string{"client_secret"},
		},
		{
			name:        "an empty secret is not a secret",
			body:        UpdateCatalogConnectionRequest{Config: &map[string]string{"url": "http://elsewhere:8181"}, Credentials: anyMap("client_secret", "")},
			wantMissing: []string{"client_secret"},
		},
		{
			name:       "a new destination with the secret entered again runs with it",
			body:       UpdateCatalogConnectionRequest{Config: &map[string]string{"url": "http://elsewhere:8181"}, Credentials: anyMap("client_secret", "typed-again")},
			wantSecret: "typed-again",
		},
		{
			name:       "the same destination written again is not a change",
			body:       UpdateCatalogConnectionRequest{Config: &map[string]string{"url": "http://polaris:8181"}},
			wantSecret: "old-s3cr3t",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, cfg, err := h.draftConfig(conn, tt.body)
			if len(tt.wantMissing) > 0 {
				var cr *credentialsRequiredError
				if !errors.As(err, &cr) {
					t.Fatalf("err = %v, want credentials required", err)
				}
				if !slices.Equal(cr.keys, tt.wantMissing) {
					t.Fatalf("missing = %v, want %v", cr.keys, tt.wantMissing)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Secrets["client_secret"]; got != tt.wantSecret {
				t.Fatalf("secret = %q, want %q", got, tt.wantSecret)
			}
		})
	}
}
