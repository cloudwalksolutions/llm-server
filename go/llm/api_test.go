package llm_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

const weatherToolsJSON = `[{"type":"function","function":{"name":"get_weather","description":"Weather now","parameters":{"type":"object","properties":{"location":{"type":"string","enum":["Chicago","Paris"]}},"required":["location"]}}}]`

var _ = Describe("the client's life: Generate and Stream", func() {
	var (
		server   *httptest.Server
		captured map[string]any
		client   *llm.LlamaCpp
	)

	serve := func(handler func(w http.ResponseWriter, r *http.Request)) {
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&captured)
			handler(w, r)
		}))
		DeferCleanup(server.Close)
		client = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", APIKey: "sk-test", MaxRetries: new(0)})
	}

	BeforeEach(func() { captured = nil })

	It("answers a prompt with the text, usage, finish reason and timings in one flat response", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) { writeOpenAIResponse(w, "Hi there") })

		res, err := client.Generate(context.Background(), llm.Request{Prompt: "Hello"})

		Expect(err).NotTo(HaveOccurred())
		Expect(res.Text).To(Equal("Hi there"))
		Expect(res.FinishReason).To(Equal("stop"))
		Expect(res.Usage).To(Equal(llm.Usage{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8}))
		Expect(res.Timings).To(HaveKeyWithValue("predicted_per_second", 40.5))
		Expect(captured["messages"]).To(Equal([]any{map[string]any{"role": "user", "content": "Hello"}}))
		Expect(captured["model"]).To(Equal("test-model"))
	})

	It("sends the system message first and lets the request pick the model and thinking", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) { writeOpenAIResponse(w, "ok") })

		_, err := client.Generate(context.Background(), llm.Request{Prompt: "Hello", System: "Be terse.", Model: "other", Thinking: llm.ThinkingHigh})

		Expect(err).NotTo(HaveOccurred())
		Expect(captured["messages"].([]any)[0]).To(Equal(map[string]any{"role": "system", "content": "Be terse."}))
		Expect(captured["model"]).To(Equal("other"))
		Expect(captured["reasoning_effort"]).To(Equal("high"))
	})

	It("shows the model the pictures beside the prompt", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) { writeOpenAIResponse(w, "A stop sign") })
		path := filepath.Join(GinkgoT().TempDir(), "sign.png")
		Expect(os.WriteFile(path, []byte{0x89, 'P', 'N', 'G'}, 0o600)).To(Succeed())
		picture, err := llm.ImageFile(path)
		Expect(err).NotTo(HaveOccurred())

		_, err = client.Generate(context.Background(), llm.Request{Prompt: "what does the sign say", Images: []llm.Image{picture}})

		Expect(err).NotTo(HaveOccurred())
		parts := captured["messages"].([]any)[0].(map[string]any)["content"].([]any)
		Expect(parts[0]).To(Equal(map[string]any{"type": "text", "text": "what does the sign say"}))
		Expect(parts[1].(map[string]any)["image_url"]).To(Equal(map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G'})}))
	})

	It("refuses a picture whose type the server would not decode, or that it cannot read", func() {
		_, err := llm.ImageFile("scan.bmp")
		Expect(err).To(MatchError("scan.bmp is not an image the server decodes: use png, jpg, jpeg, webp or gif"))

		_, err = llm.ImageFile("/nowhere/sign.png")
		Expect(err).To(MatchError(ContainSubstring("/nowhere/sign.png")))
	})

	It("refuses bad tools before streaming anything", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) { writeOpenAIResponse(w, "ok") })

		var last error
		for _, err := range client.Stream(context.Background(), llm.Request{Prompt: "x", Tools: json.RawMessage(`[`)}) {
			last = err
		}

		Expect(last).To(MatchError(ContainSubstring("tools is not a JSON array of OpenAI tools")))
		Expect(captured).To(BeNil())
	})

	It("stops streaming when the consumer stops reading", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) { writeOpenAIStreamResponse(w, "Hello", " world") })

		var seen []llm.Event
		for ev, err := range client.Stream(context.Background(), llm.Request{Prompt: "Hello"}) {
			Expect(err).NotTo(HaveOccurred())
			seen = append(seen, ev)
			break
		}

		Expect(seen).To(Equal([]llm.Event{llm.TextDelta{Text: "Hello"}}))
	})

	It("matches no other sentinel", func() {
		Expect(errors.Is(&llm.Error{StatusCode: 500}, llm.ErrUnauthorized)).To(BeFalse())
		Expect(errors.Is(&llm.Error{StatusCode: 500}, context.Canceled)).To(BeFalse())
	})

	It("offers raw OpenAI tools untouched and hands the calls back with their arguments as JSON", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			writeOpenAIToolCallResponse(w, "get_weather", `{"location":"Chicago"}`)
		})

		res, err := client.Generate(context.Background(), llm.Request{Prompt: "weather?", Tools: json.RawMessage(weatherToolsJSON)})

		Expect(err).NotTo(HaveOccurred())
		sent, _ := json.Marshal(captured["tools"])
		Expect(sent).To(MatchJSON(weatherToolsJSON))
		Expect(res.ToolCalls).To(Equal([]llm.ToolCall{{ID: "call_123", Name: "get_weather", Arguments: json.RawMessage(`{"location":"Chicago"}`)}}))
		Expect(res.Text).To(BeEmpty())
		Expect(res.FinishReason).To(Equal("tool_calls"))
	})

	It("refuses a tools value that is not an OpenAI tools array", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) { writeOpenAIResponse(w, "ok") })

		_, err := client.Generate(context.Background(), llm.Request{Prompt: "x", Tools: json.RawMessage(`not tools`)})

		Expect(err).To(MatchError(ContainSubstring("tools is not a JSON array of OpenAI tools")))
	})

	It("keeps the model's reasoning beside the text", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			writeOpenAIResponseWithReasoning(w, "42", "Let me think.")
		})

		res, err := client.Generate(context.Background(), llm.Request{Prompt: "?"})

		Expect(err).NotTo(HaveOccurred())
		Expect(res.Text).To(Equal("42"))
		Expect(res.Reasoning).To(Equal("Let me think."))
	})

	It("streams text and reasoning as they arrive, then the whole response", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			writeOpenAIStreamWithReasoning(w, "Let me think...", "The answer is 42")
		})

		var events []llm.Event
		for ev, err := range client.Stream(context.Background(), llm.Request{Prompt: "?", Thinking: llm.ThinkingLow}) {
			Expect(err).NotTo(HaveOccurred())
			events = append(events, ev)
		}

		Expect(events[0]).To(Equal(llm.ReasoningDelta{Text: "Let me think..."}))
		Expect(events[1]).To(Equal(llm.TextDelta{Text: "The answer is 42"}))
		done := events[2].(llm.Done)
		Expect(done.Response.Text).To(Equal("The answer is 42"))
		Expect(done.Response.Reasoning).To(Equal("Let me think..."))
		Expect(done.Response.FinishReason).To(Equal("stop"))
		Expect(captured["stream"]).To(BeTrue())
	})

	It("surfaces a server error with its status and the server's words, matchable by status", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("no key, no answer"))
		})

		_, err := client.Generate(context.Background(), llm.Request{Prompt: "Hello"})

		var apiErr *llm.Error
		Expect(errors.As(err, &apiErr)).To(BeTrue(), err.Error())
		Expect(apiErr.StatusCode).To(Equal(401))
		Expect(apiErr.Body).To(Equal("no key, no answer"))
		Expect(errors.Is(err, llm.ErrUnauthorized)).To(BeTrue())
		Expect(errors.Is(err, llm.ErrNotFound)).To(BeFalse())
	})

	It("surfaces a streamed error the same way", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })

		var last error
		for _, err := range client.Stream(context.Background(), llm.Request{Prompt: "Hello"}) {
			last = err
		}

		Expect(errors.Is(last, llm.ErrNotFound)).To(BeTrue())
	})
})

var _ = Describe("Open", func() {
	BeforeEach(func() {
		GinkgoT().Setenv("HOME", GinkgoT().TempDir())
		GinkgoT().Setenv("XDG_CONFIG_HOME", "")
		GinkgoT().Setenv("LLAMA_API_KEY", "")
	})

	It("opens the client an app needs from the settings alone", func() {
		var header string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header = r.Header.Get("Authorization")
			writeOpenAIResponse(w, "Hi")
		}))
		DeferCleanup(server.Close)
		GinkgoT().Setenv("LLM_HOST", server.URL)
		GinkgoT().Setenv("LLAMA_API_KEY", "sk-env")

		client, err := llm.Open()
		Expect(err).NotTo(HaveOccurred())
		res, err := client.Generate(context.Background(), llm.Request{Prompt: "Hello"})

		Expect(err).NotTo(HaveOccurred())
		Expect(res.Text).To(Equal("Hi"))
		Expect(header).To(Equal("Bearer sk-env"))
	})

	It("says how to name the server when the settings have none", func() {
		GinkgoT().Setenv("LLM_HOST", "")

		_, err := llm.Open()

		Expect(err).To(MatchError("no server configured: set LLM_HOST or run `cllm config set host <host>`"))
	})

	It("fails when the settings cannot be read", func() {
		GinkgoT().Setenv("HOME", "")

		_, err := llm.Open()

		Expect(err).To(MatchError(ContainSubstring("$HOME")))
	})
})
