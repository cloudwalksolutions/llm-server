package llm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"

	"github.com/cloudwalksolutions/llm-server/go/llm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/genai"
)

var _ = Describe("Ollama", func() {
	var (
		server   *httptest.Server
		model    *llm.Ollama
		captured map[string]any
	)

	capture := func(_ http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
	}

	BeforeEach(func() {
		captured = nil
	})

	AfterEach(func() {
		server.Close()
	})

	Context("when the server returns an error", func() {
		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model", HTTPClient: &http.Client{}})
		})

		It("surfaces the error for non-streaming requests", func() {
			_, err := generate(model, "Hello", false)
			Expect(err).To(MatchError(ContainSubstring("status 500")))
		})

		It("surfaces the error for streaming requests", func() {
			_, err := generate(model, "Hello", true)
			Expect(err).To(MatchError(ContainSubstring("status 500")))
		})

		It("surfaces a base URL it cannot request as an error", func() {
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: "::", Model: "test-model"})

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("failed to create request")))
		})

		It("surfaces a server it cannot reach as an error", func() {
			server.Close()

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("ollama request to")))
		})

		It("surfaces a sampling setting it cannot send as an error", func() {
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model", Temperature: math.NaN()})

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("failed to marshal request")))
		})
	})

	Context("with a successful response", func() {
		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOllamaResponse(w, "Test response")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model"})
		})

		It("is named after its model", func() {
			Expect(model.Name()).To(Equal("test-model"))
		})

		It("returns the content", func() {
			text, err := generate(model, "Hello", false)
			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Test response"))
		})

		It("surfaces an answer cut off mid-body as an error, not a short answer", func() {
			server.Config.Handler = cutOffMidStream(`{"message":{"role":"assistant",`)

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("failed to read response")))
		})

		It("surfaces an answer that is not JSON as an error", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, "<html>upstream timed out</html>")
			})

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("failed to unmarshal response")))
		})

		It("prepends system instruction to messages", func() {
			text, err := generateWithSystem(model, "Hello", "You are a helpful assistant.", false)
			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Test response"))

			messages := captured["messages"].([]any)
			Expect(messages).To(HaveLen(2))
			first := messages[0].(map[string]any)
			Expect(first["role"]).To(Equal("system"))
			Expect(first["content"]).To(Equal("You are a helpful assistant."))
		})

		It("sends only the user message without system instruction", func() {
			_, err := generate(model, "Hello", false)
			Expect(err).NotTo(HaveOccurred())

			messages := captured["messages"].([]any)
			Expect(messages).To(HaveLen(1))
			Expect(messages[0].(map[string]any)["role"]).To(Equal("user"))
		})

		It("sends think=false so a reasoning model returns the answer directly, not its reasoning", func() {
			_, err := generate(model, "Hello", false)
			Expect(err).NotTo(HaveOccurred())
			Expect(captured["think"]).To(Equal(false))
		})
	})

	Context("with a thinking level", func() {
		It("asks the model to think with that much effort", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOllamaResponse(w, "Test response")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model", Thinking: llm.ThinkingHigh})

			_, err := generate(model, "Hello", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(captured["think"]).To(Equal("high"))
		})
	})

	Context("with sampling settings", func() {
		It("sends them as Ollama options, the only place its chat API reads them", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOllamaResponse(w, "ok")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model", Temperature: 0.2, TopK: 40, MaxTokens: 4096})

			_, err := generate(model, "Hello", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(captured["options"]).To(Equal(map[string]any{"temperature": 0.2, "top_k": 40.0, "num_predict": 4096.0}))
			Expect(captured).NotTo(HaveKey("temperature"))
			Expect(captured).NotTo(HaveKey("max_tokens"))
		})
	})

	Context("with thinking content", func() {
		It("returns non-streamed thinking as a thought beside the answer, in one response", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeOllamaResponseWithThinking(w, "Let me think...", "The answer is 42")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model"})

			responses, err := collectResponses(model, userRequest("What is the answer?"), false)

			Expect(err).NotTo(HaveOccurred())
			Expect(responses).To(HaveLen(1))
			Expect(responses[0].Content.Parts).To(Equal([]*genai.Part{
				{Text: "Let me think...", Thought: true},
				{Text: "The answer is 42"},
			}))
		})

		It("streams thinking as thoughts and ends with the thinking beside the answer", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeOllamaStreamWithThinking(w, "Let me think...", "The answer is 42")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model", Thinking: llm.ThinkingMedium})

			responses, err := collectResponses(model, userRequest("What is the answer?"), true)

			Expect(err).NotTo(HaveOccurred())
			Expect(responses[0].Partial).To(BeTrue())
			Expect(responses[0].Content.Parts).To(Equal([]*genai.Part{{Text: "Let me think...", Thought: true}}))
			final := responses[len(responses)-1]
			Expect(final.Partial).To(BeFalse())
			Expect(final.Content.Parts).To(Equal([]*genai.Part{
				{Text: "Let me think...", Thought: true},
				{Text: "The answer is 42"},
			}))
		})

		It("stops after the first thought when the consumer stops reading", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeOllamaStreamWithThinking(w, "Let me think...", "The answer is 42")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model", Thinking: llm.ThinkingMedium})

			var seen []*genai.Part
			for resp, err := range model.GenerateContent(context.Background(), userRequest("What is the answer?"), true) {
				Expect(err).NotTo(HaveOccurred())
				seen = append(seen, resp.Content.Parts...)
				break
			}

			Expect(seen).To(Equal([]*genai.Part{{Text: "Let me think...", Thought: true}}))
		})
	})

	Context("with streaming enabled", func() {
		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOllamaStreamResponse(w, "Hello", " world", "!")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model"})
		})

		It("assembles streamed chunks into the full response", func() {
			text, err := generate(model, "Hello", true)
			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Hello world!"))
			Expect(captured["stream"]).To(BeTrue())
		})

		It("emits full accumulated text in final non-partial event for session history", func() {
			text, err := collectFinalNonPartialText(model, true)
			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Hello world!"))
		})

		It("ignores blank lines and lines that are not chunks, and still assembles the rest", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, "\nnot a chunk\n")
				writeOllamaStreamResponse(w, "Hello", " world")
			})

			text, err := generate(model, "Hello", true)

			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Hello world"))
		})

		It("stops after the first chunk when the consumer stops reading", func() {
			var seen []string
			for resp, err := range model.GenerateContent(context.Background(), userRequest("Hello"), true) {
				Expect(err).NotTo(HaveOccurred())
				seen = append(seen, llm.ExtractText(resp.Content))
				break
			}

			Expect(seen).To(Equal([]string{"Hello"}))
		})

		It("surfaces a stream cut off mid-answer as an error, not a short answer", func() {
			server.Config.Handler = cutOffMidStream(`{"message":{"role":"assistant","content":"Hel"},"done":false}` + "\n")

			_, err := generate(model, "Hello", true)

			Expect(err).To(MatchError(ContainSubstring("stream")))
		})

		It("surfaces token usage on the final streamed response", func() {
			usage, err := collectUsage(model, true)
			Expect(err).NotTo(HaveOccurred())
			Expect(usage).NotTo(BeNil())
			Expect(usage.PromptTokenCount).To(Equal(int32(5)))
			Expect(usage.CandidatesTokenCount).To(Equal(int32(3)))
		})
	})

	Context("IsAvailable", func() {
		var tags http.HandlerFunc

		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tags(w, r)
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model", HTTPClient: &http.Client{}})
		})

		It("is available when the server lists its models", func() {
			var path string
			tags = func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				_, _ = fmt.Fprint(w, `{"models":[]}`)
			}

			Expect(model.IsAvailable(context.Background())).To(BeTrue())
			Expect(path).To(Equal("/api/tags"))
		})

		It("is unavailable when the server refuses to list its models", func() {
			tags = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}

			Expect(model.IsAvailable(context.Background())).To(BeFalse())
		})

		It("is unavailable when the server cannot be reached", func() {
			server.Close()

			Expect(model.IsAvailable(context.Background())).To(BeFalse())
		})

		It("is unavailable at a base URL it cannot request", func() {
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: "::", Model: "test-model"})

			Expect(model.IsAvailable(context.Background())).To(BeFalse())
		})
	})

	Context("with tool calling", func() {
		It("includes tool declarations in the request to the LLM", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOllamaResponse(w, "No tools needed")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model"})

			_, err := collectText(model, weatherRequest("What is the weather?"), false)

			Expect(err).NotTo(HaveOccurred())
			tools := captured["tools"].([]any)
			Expect(tools).To(HaveLen(1))
			fn := tools[0].(map[string]any)["function"].(map[string]any)
			Expect(fn["name"]).To(Equal("get_weather"))
		})

		It("sends tool-call arguments back as JSON objects, as the native API requires", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOllamaResponse(w, "It is sunny")
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model"})

			text, err := generateWithFunctionResponse(model, "get_weather", map[string]any{"temp": 72})

			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("It is sunny"))
			messages := captured["messages"].([]any)
			call := messages[1].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
			Expect(call["name"]).To(Equal("get_weather"))
			Expect(call["arguments"]).To(BeAssignableToTypeOf(map[string]any{}))
			Expect(messages[2].(map[string]any)["role"]).To(Equal("tool"))
		})

		It("parses streamed tool_calls into a final FunctionCall part", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeOllamaStreamToolCallResponse(w, "get_weather", map[string]any{"location": "Chicago"})
			}))
			model = llm.NewOllama(llm.OllamaConfig{BaseURL: server.URL, Model: "test-model"})

			fc := collectFunctionCall(model, userRequest("What is the weather?"), true)

			Expect(fc).NotTo(BeNil())
			Expect(fc.Name).To(Equal("get_weather"))
			Expect(fc.Args).To(HaveKeyWithValue("location", "Chicago"))
		})
	})
})
