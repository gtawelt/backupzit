package testutil

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
)

// AzurePut is one Put Blob request the fake Azure endpoint received.
type AzurePut struct {
	Path       string
	ContentMD5 string
	Body       []byte
}

// AzureServer is an in-memory Azure Blob endpoint for tests: it answers the
// container properties check of OpenAzure and records every Put Blob.
type AzureServer struct {
	srv *httptest.Server
	// Endpoint is the URL to put into ?endpoint= of an azure:// location.
	Endpoint string

	mu   sync.Mutex
	puts []AzurePut
}

// StartAzureServer starts a fake Azure Blob endpoint for the container.
func StartAzureServer(container string) (*AzureServer, error) {
	s := &AzureServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet: // the container GetProperties check of OpenAzure
			if r.URL.Path != "/"+container {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodPut: // Put Blob; the SDK path-escapes the whole blob name
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			s.mu.Lock()
			s.puts = append(s.puts, AzurePut{Path: r.URL.Path, ContentMD5: r.Header.Get("Content-MD5"), Body: body})
			s.mu.Unlock()
			w.Header().Set("ETag", `"0x1"`)
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}))
	s.Endpoint = s.srv.URL
	return s, nil
}

// Puts returns a copy of the Put Blob requests received so far.
func (s *AzureServer) Puts() []AzurePut {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AzurePut(nil), s.puts...)
}

// Close stops the server.
func (s *AzureServer) Close() { s.srv.Close() }
