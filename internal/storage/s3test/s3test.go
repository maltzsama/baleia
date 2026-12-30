// Package s3test is a minimal in-memory S3 server for tests of which store,
// bucket and credential a client uses.
package s3test

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Request is one call the server received.
type Request struct {
	Method    string
	Bucket    string
	Key       string
	AccessKey string
}

// Server holds objects by "bucket/key".
type Server struct {
	// URL is the server's endpoint.
	URL string

	mu       sync.Mutex
	objects  map[string][]byte
	requests []Request
	denied   map[string]bool
	missing  map[string]bool
}

// New starts a server that stops with the test.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{objects: map[string][]byte{}, denied: map[string]bool{}, missing: map[string]bool{}}
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	s.URL = hs.URL
	return s
}

// Deny makes every object call on a bucket answer 403 AccessDenied.
func (s *Server) Deny(bucket string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denied[bucket] = true
}

// Remove makes a bucket not exist.
func (s *Server) Remove(bucket string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.missing[bucket] = true
}

// Set stores an object.
func (s *Server) Set(bucket, key string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[bucket+"/"+key] = data
}

// Object returns a stored object.
func (s *Server) Object(bucket, key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[bucket+"/"+key]
	return data, ok
}

// Requests returns the calls received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// ServeHTTP answers bucket checks and object PUT, GET and HEAD.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// Authorization: AWS4-HMAC-SHA256 Credential=<access key>/<date>/...
	_, credential, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
	access, _, _ := strings.Cut(credential, "/")

	var body []byte
	if r.Method == http.MethodPut {
		body = readBody(r)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{Method: r.Method, Bucket: bucket, Key: key, AccessKey: access})

	switch {
	case key == "" && r.URL.Query().Has("location"):
		_, _ = io.WriteString(w, `<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`)
	case s.missing[bucket]:
		fail(w, http.StatusNotFound, "NoSuchBucket")
	case key == "":
		w.WriteHeader(http.StatusOK)
	case s.denied[bucket]:
		fail(w, http.StatusForbidden, "AccessDenied")
	case r.Method == http.MethodPut:
		s.objects[bucket+"/"+key] = body
		w.Header().Set("ETag", `"0"`)
	default:
		data, ok := s.objects[bucket+"/"+key]
		if !ok {
			fail(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("ETag", `"0"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Unix(1, 0), bytes.NewReader(data))
	}
}

func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<Error><Code>"+code+"</Code></Error>")
}

// readBody undoes the aws-chunked encoding a client signs plain HTTP uploads
// with.
func readBody(r *http.Request) []byte {
	if !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
		data, _ := io.ReadAll(r.Body)
		return data
	}
	in := bufio.NewReader(r.Body)
	var out []byte
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return out
		}
		hexSize, _, _ := strings.Cut(strings.TrimSpace(line), ";")
		size, err := strconv.ParseInt(hexSize, 16, 64)
		if err != nil || size == 0 {
			return out
		}
		chunk := make([]byte, size+2) // the data and its CRLF
		if _, err := io.ReadFull(in, chunk); err != nil {
			return out
		}
		out = append(out, chunk[:size]...)
	}
}
