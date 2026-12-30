package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// TestNew_SigningRegion: a configured region signs every request and skips the
// bucket-location lookup that region-strict stores reject (#510); without one
// the client still discovers it, as AWS, MinIO and RustFS expect.
func TestNew_SigningRegion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		region         string
		expectedScope  string
		expectLocation bool
	}{
		{
			name:          "configured region",
			region:        "sa-saopaulo-1",
			expectedScope: "/sa-saopaulo-1/s3/aws4_request",
		},
		{
			name:           "discovered region",
			expectedScope:  "/us-east-1/s3/aws4_request",
			expectLocation: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var (
				mu       sync.Mutex
				auths    []string
				location bool
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.URL.Query().Has("location") {
					location = true
					w.Header().Set("Content-Type", "application/xml")
					_, _ = w.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`))
					return
				}
				auths = append(auths, r.Header.Get("Authorization"))
			}))
			t.Cleanup(srv.Close)

			c, err := New(Options{
				Endpoint:  srv.URL,
				AccessKey: "key",
				SecretKey: "secret",
				Bucket:    "results",
				Region:    tt.region,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := c.Health(context.Background()); err != nil {
				t.Fatalf("Health: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if location != tt.expectLocation {
				t.Errorf("bucket-location lookup = %v, want %v", location, tt.expectLocation)
			}
			if len(auths) == 0 {
				t.Fatal("no signed bucket request reached the server")
			}
			for _, a := range auths {
				if !strings.Contains(a, tt.expectedScope) {
					t.Errorf("Authorization %q does not sign for %q", a, tt.expectedScope)
				}
			}
		})
	}
}

// fakeStore answers every object request with the given status and S3 error
// code, as a store does for a key that is not there; its bucket exists.
func fakeStore(t *testing.T, status int, code string) *S3Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`))
			return
		}
		if isBucket(r) {
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(Options{Endpoint: srv.URL, AccessKey: "key", SecretKey: "secret", Bucket: "results", Region: "us-east-1"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// isBucket reports a request about the bucket itself, not about an object.
func isBucket(r *http.Request) bool { return strings.Trim(r.URL.Path, "/") == "results" }

// TestS3Client_MissingBucket: with no bucket, every read says so instead of
// reporting the object as not there, though HEAD answers both alike; and a read
// that succeeds never asks about the bucket.
func TestS3Client_MissingBucket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reads := map[string]func(c *S3Client) error{
		"GetReader":   func(c *S3Client) error { _, _, err := c.GetReader(ctx, "k"); return err },
		"Get":         func(c *S3Client) error { _, _, err := c.Get(ctx, "k"); return err },
		"NewReaderAt": func(c *S3Client) error { _, err := c.NewReaderAt(ctx, "k"); return err },
		"Has":         func(c *S3Client) error { _, err := c.Has(ctx, "k"); return err },
	}
	serve := func(t *testing.T, handler http.HandlerFunc) *S3Client {
		t.Helper()
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		c, err := New(Options{Endpoint: srv.URL, AccessKey: "key", SecretKey: "secret", Bucket: "results", Region: "us-east-1"})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		return c
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			missing := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
			err := read(missing)
			if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "bucket") {
				t.Errorf("missing bucket: %v, want an error naming the bucket", err)
			}
			broken := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if isBucket(r) {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			})
			if err := read(broken); err == nil || errors.Is(err, ErrNotFound) {
				t.Errorf("bucket that cannot be checked: %v, want an error that is not ErrNotFound", err)
			}

			var asked bool
			var mu sync.Mutex
			there := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if isBucket(r) {
					mu.Lock()
					asked = true
					mu.Unlock()
				}
				w.Header().Set("Content-Length", "4")
				w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
				if r.Method != http.MethodHead {
					_, _ = w.Write([]byte("rows"))
				}
			})
			if err := read(there); err != nil {
				t.Fatalf("present object: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if asked {
				t.Error("a successful read asked about the bucket")
			}
		})
	}
}

// TestS3Client_ObjectNotFound: an object that is not there is ErrNotFound for
// every way of reading it, so a handler can answer 404; a server failure or a
// refusal is not, and stays an error a retry may fix (#1298). A HEAD answer has
// no body, so minio-go reads any 404 on an object as NoSuchKey, a missing bucket
// included: the object is not there either way.
func TestS3Client_ObjectNotFound(t *testing.T) {
	t.Parallel()

	reads := map[string]func(c *S3Client) error{
		"GetReader": func(c *S3Client) error {
			r, _, err := c.GetReader(context.Background(), "k")
			if r != nil {
				_ = r.Close()
			}
			return err
		},
		"Get": func(c *S3Client) error {
			_, _, err := c.Get(context.Background(), "k")
			return err
		},
		"NewReaderAt": func(c *S3Client) error {
			_, err := c.NewReaderAt(context.Background(), "k")
			return err
		},
	}
	tests := []struct {
		name     string
		status   int
		code     string
		wantGone bool
	}{
		{name: "missing key", status: http.StatusNotFound, code: "NoSuchKey", wantGone: true},
		{name: "server failure", status: http.StatusInternalServerError, code: "InternalError"},
		{name: "access denied", status: http.StatusForbidden, code: "AccessDenied"},
	}
	for _, tt := range tests {
		for name, read := range reads {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				err := read(fakeStore(t, tt.status, tt.code))
				if err == nil {
					t.Fatal("read of an unavailable object returned no error")
				}
				if got := errors.Is(err, ErrNotFound); got != tt.wantGone {
					t.Errorf("errors.Is(err, ErrNotFound) = %v, want %v (err: %v)", got, tt.wantGone, err)
				}
			})
		}
	}
}

// rangeStore answers a stat with size bytes and every read with get.
func rangeStore(t *testing.T, size int, get http.HandlerFunc) *S3Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(size))
			w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
			return
		}
		get(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Options{Endpoint: srv.URL, AccessKey: "key", SecretKey: "secret", Bucket: "results", Region: "us-east-1"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// TestObjectReaderAt_ShortRange: a range answered with fewer bytes than the
// object holds is a failure, never the end of the object.
func TestObjectReaderAt_ShortRange(t *testing.T) {
	t.Parallel()
	c := rangeStore(t, 100, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-9/100")
		w.Header().Set("Content-Length", "10")
		w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(make([]byte, 10))
	})
	ra, err := c.NewReaderAt(context.Background(), "k")
	if err != nil {
		t.Fatalf("NewReaderAt: %v", err)
	}
	n, err := ra.ReadAt(make([]byte, 50), 0)
	if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt of a cut range = %d, %v; want io.ErrUnexpectedEOF", n, err)
	}
}

// TestObjectReaderAt_Gone: an object deleted after it was opened reads as
// ErrNotFound.
func TestObjectReaderAt_Gone(t *testing.T) {
	t.Parallel()
	c := rangeStore(t, 100, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code><Message>NoSuchKey</Message></Error>`))
	})
	ra, err := c.NewReaderAt(context.Background(), "k")
	if err != nil {
		t.Fatalf("NewReaderAt: %v", err)
	}
	if _, err := ra.ReadAt(make([]byte, 50), 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadAt of a deleted object = %v, want ErrNotFound", err)
	}
}

// TestS3Client_TransportErrorsNameNoObject: callers log what a failed call
// returns, and an object key names a user's execution.
func TestS3Client_TransportErrorsNameNoObject(t *testing.T) {
	t.Parallel()
	// A certificate nobody signed fails the request at once, without retries,
	// with an error that names the whole URL.
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	c, err := New(Options{Endpoint: srv.URL, AccessKey: "key", SecretKey: "secret", Bucket: "results", Region: "us-east-1", UseSSL: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const key = "query-results/secret-object"
	for name, call := range map[string]func() error{
		"GetReader":   func() error { _, _, err := c.GetReader(ctx, key); return err },
		"NewReaderAt": func() error { _, err := c.NewReaderAt(ctx, key); return err },
		"Has":         func() error { _, err := c.Has(ctx, key); return err },
		"PutStream": func() error {
			_, err := c.PutStream(ctx, key, strings.NewReader("rows"), "text/plain")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := call(); err == nil || strings.Contains(err.Error(), "secret-object") {
				t.Errorf("%s = %v", name, err)
			}
		})
	}
}
