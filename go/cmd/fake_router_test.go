package cmd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
)

type fakeRouter struct {
	key    string
	models []string

	broken    bool
	truncated bool
	garbage   bool
	unhealthy bool
	flaky     int

	chat func(w http.ResponseWriter, body map[string]any)

	mu    sync.Mutex
	asked []*http.Request
	chats []map[string]any
}

func sse(w http.ResponseWriter, chunks ...any) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, chunk := range chunks {
		text, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", text)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func delta(delta map[string]any) map[string]any {
	return map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}}
}

func finished(reason string) map[string]any {
	return map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": reason}}}
}

var usageChunk = map[string]any{
	"choices": []any{},
	"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
	"timings": map[string]any{"prompt_n": 5, "predicted_n": 2, "predicted_per_second": 40.5},
}

func callingWeather(w http.ResponseWriter, _ map[string]any) {
	sse(w, delta(map[string]any{"role": "assistant", "content": nil}),
		delta(map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_123", "type": "function", "function": map[string]any{"name": "get_weather", "arguments": `{"loca`}}}}),
		delta(map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": `tion":"Chicago"}`}}}}),
		finished("tool_calls"), usageChunk)
}

func callingBadly(w http.ResponseWriter, _ map[string]any) {
	sse(w, delta(map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "get_weather", "arguments": `{"location": `}}}}),
		finished("tool_calls"))
}

func cutOff(w http.ResponseWriter, _ map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	text, _ := json.Marshal(delta(map[string]any{"content": "Hello"}))
	fmt.Fprintf(w, "data: %s\n\n", text)
	w.(http.Flusher).Flush()
	panic(http.ErrAbortHandler)
}

func cutShort(w http.ResponseWriter, _ map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Content-Length", "1000")
	text, _ := json.Marshal(delta(map[string]any{"content": "Hello"}))
	fmt.Fprintf(w, "data: %s\n\n", text)
}

func endsEarly(w http.ResponseWriter, _ map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	text, _ := json.Marshal(delta(map[string]any{"content": "Hello"}))
	fmt.Fprintf(w, "data: %s\n\n", text)
}

func failingShort(w http.ResponseWriter, _ map[string]any) {
	w.Header().Set("Content-Length", "1000")
	w.WriteHeader(http.StatusInternalServerError)
	fmt.Fprint(w, "the router")
}

func notJSON(w http.ResponseWriter, _ map[string]any) {
	fmt.Fprint(w, "<html>not a router</html>")
}

func withJunk(w http.ResponseWriter, _ map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, "data: {not json\n\n")
	sse(w, delta(map[string]any{"content": "42"}), finished("stop"), usageChunk)
}

func thinking(w http.ResponseWriter, _ map[string]any) {
	sse(w, delta(map[string]any{"role": "assistant", "content": nil}), delta(map[string]any{"reasoning_content": "Let me "}),
		delta(map[string]any{"reasoning_content": "think."}), delta(map[string]any{"content": "42"}), finished("stop"), usageChunk)
}

func helloWorld(w http.ResponseWriter, body map[string]any) {
	if body["stream"] != true {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "a",
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "Hello world"}, "finish_reason": "stop"}},
			"usage":   usageChunk["usage"],
			"timings": usageChunk["timings"],
		})
		return
	}
	sse(w, delta(map[string]any{"role": "assistant", "content": nil}), delta(map[string]any{"content": "Hello"}),
		delta(map[string]any{"content": " world"}), finished("stop"), usageChunk)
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
		if f.unhealthy {
			http.Error(w, "no upstream", http.StatusServiceUnavailable)
			return
		}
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
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	case "/v1/chat/completions":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.chats = append(f.chats, body)
		stillFlaky := f.flaky > 0
		f.flaky--
		f.mu.Unlock()
		if stillFlaky {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "loading", http.StatusServiceUnavailable)
			return
		}
		if model, ok := body["model"]; ok && !slices.Contains(f.models, model.(string)) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":{"message":"model not found: %s; GET /v1/models with your key lists them","type":"invalid_request_error","param":"model"}}`+"\n", model)
			return
		}
		if f.chat == nil {
			f.chat = helloWorld
		}
		f.chat(w, body)
	default:
		http.NotFound(w, r)
	}
}
