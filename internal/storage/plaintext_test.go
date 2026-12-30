package storage

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestNewWarnsAboutPlaintext(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	build := func(endpoint string, useSSL bool) string {
		t.Helper()
		out.Reset()
		if _, err := New(Options{
			Endpoint: endpoint, AccessKey: "warn-access", SecretKey: "warn-secret",
			Bucket: "b", UseSSL: useSSL, Logger: logger,
		}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	for _, quiet := range []string{"localhost:9000", "http://127.0.0.1:9000", "127.8.0.1", "[::1]:9000", "LOCALHOST"} {
		if got := build(quiet, false); got != "" {
			t.Errorf("New(%q) logged %q, want nothing for a loopback endpoint", quiet, got)
		}
	}
	if got := build("tls.example.test:9000", true); got != "" {
		t.Errorf("New with TLS logged %q", got)
	}

	got := build("http://plain.example.test:9000", false)
	if !strings.Contains(got, "level=WARN") || !strings.Contains(got, "plain.example.test:9000") {
		t.Fatalf("New logged %q, want a warning naming the host", got)
	}
	if strings.Contains(got, "warn-access") || strings.Contains(got, "warn-secret") {
		t.Errorf("the warning holds a credential: %q", got)
	}
	if again := build("plain.example.test:9000", false); again != "" {
		t.Errorf("second client logged %q, want one warning per host", again)
	}
}
