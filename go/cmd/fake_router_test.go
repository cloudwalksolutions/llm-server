package cmd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"

	. "github.com/onsi/ginkgo/v2"
)

type fakeRouter struct {
	key    string
	models []string

	broken    bool
	truncated bool
	garbage   bool

	mu    sync.Mutex
	asked []*http.Request
}

func serving(f *fakeRouter) *fakeRouter {
	server := httptest.NewServer(f)
	DeferCleanup(server.Close)
	GinkgoT().Setenv("LLM_HOST", server.URL)
	GinkgoT().Setenv("LLAMA_API_KEY", f.key)
	return f
}

func (f *fakeRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.asked = append(f.asked, r)
	f.mu.Unlock()
	if r.URL.Path == "/health" {
		fmt.Fprint(w, "OK\n")
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.key {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.broken {
		http.Error(w, "the router is on fire", http.StatusInternalServerError)
		return
	}
	switch r.URL.Path {
	case "/v1/models":
		if f.truncated {
			w.Header().Set("Content-Length", "1000")
			fmt.Fprint(w, `{"object":"list"`)
			return
		}
		if f.garbage {
			fmt.Fprint(w, "<html>not a router</html>")
			return
		}
		var data []map[string]string
		for _, id := range f.models {
			data = append(data, map[string]string{"id": id, "object": "model", "owned_by": "llama-server"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	default:
		http.NotFound(w, r)
	}
}
