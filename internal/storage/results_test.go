package storage

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// bucketStore is a fake S3 bucket that lists pageSize objects at a time and
// takes multi-object deletes; keys in denied cannot be deleted.
type bucketStore struct {
	mu       sync.Mutex
	keys     []string
	denied   map[string]bool
	pageSize int
	lists    int
	deletes  int
	requests int
}

func (b *bucketStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.requests++
	w.Header().Set("Content-Type", "application/xml")
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && q.Get("list-type") == "2":
		b.lists++
		var matching []string
		for _, k := range b.keys {
			if strings.HasPrefix(k, q.Get("prefix")) {
				matching = append(matching, k)
			}
		}
		from, _ := strconv.Atoi(q.Get("continuation-token"))
		to := min(from+b.pageSize, len(matching))
		_, _ = fmt.Fprintf(w, `<ListBucketResult><IsTruncated>%t</IsTruncated><NextContinuationToken>%d</NextContinuationToken>`, to < len(matching), to)
		for _, k := range matching[from:to] {
			_, _ = fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>7</Size><LastModified>2026-01-02T15:04:05.000Z</LastModified></Contents>`, k)
		}
		_, _ = fmt.Fprint(w, `</ListBucketResult>`)
	case r.Method == http.MethodPost && q.Has("delete"):
		b.deletes++
		var req struct {
			Objects []struct {
				Key string `xml:"Key"`
			} `xml:"Object"`
		}
		if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `<DeleteResult>`)
		for _, o := range req.Objects {
			if b.denied[o.Key] {
				_, _ = fmt.Fprintf(w, `<Error><Key>%s</Key><Code>AccessDenied</Code><Message>denied</Message></Error>`, o.Key)
				continue
			}
			b.keys = slices.DeleteFunc(b.keys, func(k string) bool { return k == o.Key })
			_, _ = fmt.Fprintf(w, `<Deleted><Key>%s</Key></Deleted>`, o.Key)
		}
		_, _ = fmt.Fprint(w, `</DeleteResult>`)
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func newBucket(t *testing.T, b *bucketStore) *S3Client {
	t.Helper()
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	c, err := New(Options{Endpoint: srv.URL, AccessKey: "key", SecretKey: "secret", Bucket: "results", Region: "us-east-1"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestListResults(t *testing.T) {
	t.Parallel()
	b := &bucketStore{pageSize: 2, keys: []string{"audit/a", "query-results/a", "query-results/b", "query-results/c", "query-results/d/1/0", "query-resultsx/e"}}
	c := newBucket(t, b)

	var got []string
	err := c.ListResults(context.Background(), func(o ResultObject) error {
		if o.Size != 7 || o.LastModified.Year() != 2026 {
			t.Errorf("object = %+v", o)
		}
		got = append(got, o.Key)
		return nil
	})
	if err != nil {
		t.Fatalf("ListResults: %v", err)
	}
	if want := []string{"query-results/a", "query-results/b", "query-results/c", "query-results/d/1/0"}; !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	if b.lists != 2 {
		t.Errorf("list requests = %d, want 2 pages", b.lists)
	}

	stop := errors.New("stop")
	if err := c.ListResults(context.Background(), func(ResultObject) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("ListResults = %v, want the callback's error", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.ListResults(cancelled, func(ResultObject) error { return nil }); err == nil {
		t.Error("a cancelled listing reported success")
	}
}

// TestDeleteResults_OnlyResults: nothing outside query-results/ can be deleted,
// and one such key refuses the whole call before any request.
func TestDeleteResults_OnlyResults(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"", "query-results/", "audit/audit/2026/01/02/manifest.json", "data-policies/bundles/x.tar.gz",
		"query-results", "query-resultsx/a", "/query-results/a", "query-results/../audit/a", "query-results/a/..", "query-results//a", "query-results/./a", "Query-Results/a",
	} {
		b := &bucketStore{pageSize: 10}
		c := newBucket(t, b)
		failed, err := c.DeleteResults(context.Background(), []string{"query-results/ok", bad})
		if !errors.Is(err, ErrNotAResult) || len(failed) != 2 {
			t.Errorf("DeleteResults(%q) = %v, %v; want both, ErrNotAResult", bad, failed, err)
		}
		if b.requests != 0 {
			t.Errorf("DeleteResults(%q) reached the store", bad)
		}
	}
}

func TestDeleteResults_BatchesAndPartialFailure(t *testing.T) {
	t.Parallel()
	keys := make([]string, 2500)
	for i := range keys {
		keys[i] = fmt.Sprintf("query-results/e/%04d", i)
	}
	b := &bucketStore{pageSize: 1000, keys: slices.Clone(keys), denied: map[string]bool{keys[1]: true, keys[2000]: true}}
	c := newBucket(t, b)
	failed, err := c.DeleteResults(context.Background(), keys)
	if err == nil || !slices.Equal(failed, []string{keys[1], keys[2000]}) {
		t.Fatalf("DeleteResults = %v, %v; want the 2 denied", failed, err)
	}
	if b.deletes != 3 {
		t.Errorf("delete requests = %d, want 3 batches", b.deletes)
	}
	if want := []string{keys[1], keys[2000]}; !slices.Equal(b.keys, want) {
		t.Errorf("left %d objects, want the 2 denied ones", len(b.keys))
	}
}

// TestDeleteResults_StoreFailure: a failed request counts every object of it.
func TestDeleteResults_StoreFailure(t *testing.T) {
	t.Parallel()
	c := fakeStore(t, http.StatusForbidden, "AccessDenied")
	failed, err := c.DeleteResults(context.Background(), []string{"query-results/a", "query-results/b"})
	if len(failed) != 2 || err == nil {
		t.Fatalf("DeleteResults = %v, %v; want 2 failures", failed, err)
	}
}

// TestDeleteResults_ErrorNamesNoObject: a delete sent one object at a time (as
// for stores without multi-object delete) or that never got an answer must not
// put the object's key in the error.
func TestDeleteResults_ErrorNamesNoObject(t *testing.T) {
	t.Parallel()
	err := withoutURL(&url.Error{Op: "Delete", URL: "http://store/results/query-results/secret-object", Err: io.ErrUnexpectedEOF})
	if !errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "secret-object") {
		t.Errorf("withoutURL = %v", err)
	}
	c, nerr := New(Options{Endpoint: "127.0.0.1:1", AccessKey: "key", SecretKey: "secret", Bucket: "results", Region: "us-east-1"})
	if nerr != nil {
		t.Fatal(nerr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	failed, err := c.DeleteResults(ctx, []string{"query-results/secret-object"})
	if len(failed) != 1 || err == nil || strings.Contains(err.Error(), "secret-object") {
		t.Errorf("DeleteResults = %v, %v", failed, err)
	}
}
