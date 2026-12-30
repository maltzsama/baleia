package api

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/iotest"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// TestResultResponseAborts: a result that fails part way must reach the client
// as a failed download, through the recoverer, however little or much of it was
// sent; never as a complete one, and with nothing appended.
func TestResultResponseAborts(t *testing.T) {
	t.Parallel()
	for name, size := range map[string]int{"before anything is flushed": 10, "after the headers left": 1 << 20} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mux := chi.NewRouter()
			mux.Use(middleware.Recoverer)
			mux.Get("/result", func(w http.ResponseWriter, _ *http.Request) {
				broken := io.MultiReader(bytes.NewReader(make([]byte, size)), iotest.ErrReader(errors.New("corrupt block")))
				err := arrowStreamResponse{
					reader: io.NopCloser(broken), contentType: "text/csv", logger: slog.New(slog.DiscardHandler),
				}.VisitGetResultsResponse(w)
				t.Errorf("the response returned (%v) instead of aborting", err)
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			resp, err := http.Get(srv.URL + "/result")
			if err != nil {
				return // the connection was cut before the headers
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err == nil {
				t.Fatalf("status %d, %d bytes read as a complete download", resp.StatusCode, len(body))
			}
		})
	}
}
