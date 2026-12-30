// Package s3test is a minimal in-memory S3 server for tests of which store,
// bucket and credential a client uses, and of what it stores: single and
// multipart uploads, ranged reads, listing and multi-object deletes.
package s3test

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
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
	uploads  map[string]map[int][]byte // parts of the multipart uploads open
	uploadID int
	requests []Request
	denied   map[string]bool
	missing  map[string]bool
}

// New starts a server that stops with the test.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{objects: map[string][]byte{}, uploads: map[string]map[int][]byte{}, denied: map[string]bool{}, missing: map[string]bool{}}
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

// Allow takes a Deny back.
func (s *Server) Allow(bucket string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.denied, bucket)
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

// Keys lists the objects of a bucket, in order.
func (s *Server) Keys(bucket string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.objects {
		if key, ok := strings.CutPrefix(k, bucket+"/"); ok {
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out
}

// Requests returns the calls received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// ServeHTTP answers bucket checks, object PUT, GET, HEAD and uploads in parts,
// listings and multi-object deletes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// Authorization: AWS4-HMAC-SHA256 Credential=<access key>/<date>/...
	_, credential, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
	access, _, _ := strings.Cut(credential, "/")

	var body []byte
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		body = readBody(r)
	}
	q := r.URL.Query()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{Method: r.Method, Bucket: bucket, Key: key, AccessKey: access})

	switch {
	case key == "" && r.URL.Query().Has("location"):
		_, _ = io.WriteString(w, `<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`)
	case s.missing[bucket]:
		fail(w, http.StatusNotFound, "NoSuchBucket")
	case key == "" && q.Get("list-type") == "2":
		s.list(w, bucket, q.Get("prefix"))
	case key == "" && q.Has("delete"):
		s.deleteMany(w, bucket, body)
	case key == "":
		w.WriteHeader(http.StatusOK)
	case s.denied[bucket]:
		fail(w, http.StatusForbidden, "AccessDenied")
	case r.Method == http.MethodPost && q.Has("uploads"):
		s.uploadID++
		id := strconv.Itoa(s.uploadID)
		s.uploads[id] = map[int][]byte{}
		_, _ = fmt.Fprintf(w, "<InitiateMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>", bucket, key, id) //nolint:gosec // XML answer of a test fake
	case q.Has("uploadId"):
		s.multipart(w, r.Method, bucket, key, q.Get("uploadId"), q.Get("partNumber"), body)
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

func (s *Server) multipart(w http.ResponseWriter, method, bucket, key, id, part string, body []byte) {
	parts, open := s.uploads[id]
	switch {
	case !open:
		fail(w, http.StatusNotFound, "NoSuchUpload")
	case method == http.MethodPut:
		n, _ := strconv.Atoi(part)
		parts[n] = body
		w.Header().Set("ETag", `"0"`)
	case method == http.MethodDelete:
		delete(s.uploads, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		var data []byte
		for _, n := range slices.Sorted(maps.Keys(parts)) {
			data = append(data, parts[n]...)
		}
		delete(s.uploads, id)
		s.objects[bucket+"/"+key] = data
		_, _ = fmt.Fprintf(w, `<CompleteMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><ETag>"0"</ETag></CompleteMultipartUploadResult>`, bucket, key) //nolint:gosec // XML answer of a test fake
	}
}

// list answers every object of the prefix in one page.
func (s *Server) list(w http.ResponseWriter, bucket, prefix string) {
	var keys []string
	for k := range s.objects {
		if key, ok := strings.CutPrefix(k, bucket+"/"); ok && strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key><Size>%d</Size><LastModified>1970-01-01T00:00:01.000Z</LastModified></Contents>", k, len(s.objects[bucket+"/"+k])) //nolint:gosec // XML answer of a test fake
	}
	_, _ = io.WriteString(w, "</ListBucketResult>")
}

func (s *Server) deleteMany(w http.ResponseWriter, bucket string, body []byte) {
	var req struct {
		Objects []struct {
			Key string `xml:"Key"`
		} `xml:"Object"`
	}
	if err := xml.Unmarshal(body, &req); err != nil {
		fail(w, http.StatusBadRequest, "MalformedXML")
		return
	}
	_, _ = io.WriteString(w, "<DeleteResult>")
	for _, o := range req.Objects {
		delete(s.objects, bucket+"/"+o.Key)
		_, _ = fmt.Fprintf(w, "<Deleted><Key>%s</Key></Deleted>", o.Key) //nolint:gosec // XML answer of a test fake
	}
	_, _ = io.WriteString(w, "</DeleteResult>")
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
