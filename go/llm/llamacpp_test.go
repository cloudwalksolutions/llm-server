package llm_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/cloudwalksolutions/llm-server/go/llm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

var _ = Describe("LlamaCpp", func() {
	var (
		server   *httptest.Server
		model    *llm.LlamaCpp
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
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", MaxRetries: new(0)})
		})

		It("surfaces the error for non-streaming requests", func() {
			_, err := generate(model, "Hello", false)
			Expect(err).To(MatchError(ContainSubstring("status 500")))
		})

		It("surfaces the error for streaming requests", func() {
			_, err := generate(model, "Hello", true)
			Expect(err).To(MatchError(ContainSubstring("status 500")))
		})

		It("lets the caller tell the status and the server's words apart", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprint(w, "no key, no answer")
			})

			_, err := generate(model, "Hello", true)

			status, ok := errors.AsType[*llm.StatusError](err)
			Expect(ok).To(BeTrue(), err.Error())
			Expect(status.Status).To(Equal(401))
			Expect(status.Body).To(Equal("no key, no answer"))
			Expect(err).To(MatchError("llama.cpp returned status 401: no key, no answer"))
		})

		It("surfaces a base URL it cannot request as an error", func() {
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: "::", Model: "test-model"})

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("llama.cpp request failed")))
		})

		It("surfaces a sampling setting it cannot send as an error", func() {
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", Temperature: math.NaN()})

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("llama.cpp request failed")))
		})
	})

	Context("with a successful response", func() {
		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIResponse(w, "Hi there")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})
		})

		It("is named after its model", func() {
			Expect(model.Name()).To(Equal("test-model"))
		})

		It("returns the content", func() {
			text, err := generate(model, "Hello", false)
			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Hi there"))
			Expect(captured).NotTo(HaveKeyWithValue("stream", true))
		})

		It("returns plain spaces where the model writes no-break ones", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeOpenAIResponse(w, "Dr. Quigley's Marina")
			})

			text, err := generate(model, "Hello", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Dr. Quigley's Marina"))
		})

		It("surfaces an answer cut off mid-body as an error, not a short answer", func() {
			server.Config.Handler = cutOffMidStream(`{"choices":[`)

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("llama.cpp request failed")))
		})

		It("surfaces an answer that is not JSON as an error", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, "<html>upstream timed out</html>")
			})

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("llama.cpp request failed")))
		})

		It("surfaces token usage on the response", func() {
			usage, err := collectUsage(model, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(usage).NotTo(BeNil())
			Expect(usage.PromptTokenCount).To(Equal(int32(5)))
			Expect(usage.CandidatesTokenCount).To(Equal(int32(3)))
		})

		It("carries the server's timings on the response, verbatim", func() {
			responses, err := collectResponses(model, userRequest("Hello"), false)

			Expect(err).NotTo(HaveOccurred())
			Expect(responses[0].CustomMetadata).To(HaveKeyWithValue("timings", map[string]any{"prompt_n": 5.0, "predicted_n": 3.0, "predicted_per_second": 40.5}))
		})

		It("carries no timings when the server sends none", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, map[string]any{"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": "Hi"}}}})
			})

			responses, err := collectResponses(model, userRequest("Hello"), false)

			Expect(err).NotTo(HaveOccurred())
			Expect(responses[0].CustomMetadata).To(BeNil())
		})

		It("shows the model a picture beside the words, as a data URL", func() {
			picture := []byte{0x89, 'P', 'N', 'G', 0}
			req := &adkmodel.LLMRequest{Contents: []*genai.Content{{Role: "user", Parts: []*genai.Part{
				{Text: "what does the sign say"},
				{InlineData: &genai.Blob{MIMEType: "image/png", Data: picture}},
			}}}}

			_, err := collectText(model, req, false)

			Expect(err).NotTo(HaveOccurred())
			message := captured["messages"].([]any)[0].(map[string]any)
			Expect(message["content"]).To(Equal([]any{
				map[string]any{"type": "text", "text": "what does the sign say"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(picture)}},
			}))
		})

		It("prepends system instruction to messages", func() {
			text, err := generateWithSystem(model, "Hello", "Be helpful", false)
			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Hi there"))

			messages := captured["messages"].([]any)
			first := messages[0].(map[string]any)
			Expect(first["role"]).To(Equal("system"))
			Expect(first["content"]).To(Equal("Be helpful"))
		})

		It("sends only the sampling settings that are set", func() {
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", MaxTokens: 4096, TopP: 0.9})

			_, err := generate(model, "Hello", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(captured).To(HaveKeyWithValue("max_tokens", BeEquivalentTo(4096)))
			Expect(captured).To(HaveKeyWithValue("top_p", 0.9))
			Expect(captured).NotTo(HaveKey("temperature"))
		})

		It("sends no system message when the system instruction has no text", func() {
			_, err := generateWithSystem(model, "Hello", "", false)

			Expect(err).NotTo(HaveOccurred())
			messages := captured["messages"].([]any)
			Expect(messages).To(HaveLen(1))
			Expect(messages[0].(map[string]any)["role"]).To(Equal("user"))
		})

		It("sends API key in Authorization header", func() {
			var header string
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				header = r.Header.Get("Authorization")
				writeOpenAIResponse(w, "ok")
			})
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", APIKey: "sk-test"})

			_, err := generate(model, "Hello", false)
			Expect(err).NotTo(HaveOccurred())
			Expect(header).To(Equal("Bearer sk-test"))
		})
	})

	Context("when the response has no choices", func() {
		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]any{"choices": []any{}})
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})
		})

		It("returns an error", func() {
			_, err := generate(model, "Hello", false)
			Expect(err).To(MatchError(ContainSubstring("no choices")))
		})
	})

	Context("when a transient error precedes a successful response", func() {
		It("retries until it succeeds", func() {
			var hits int32
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if atomic.AddInt32(&hits, 1) <= 2 {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				writeOpenAIResponse(w, "Recovered")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", MaxRetries: new(2)})

			text, err := generate(model, "Hello", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("Recovered"))
			Expect(hits).To(Equal(int32(3)))
		})

		It("gives up after the configured retries", func() {
			var hits int32
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				atomic.AddInt32(&hits, 1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", MaxRetries: new(0)})

			_, err := generate(model, "Hello", false)

			Expect(err).To(MatchError(ContainSubstring("status 503")))
			Expect(hits).To(Equal(int32(1)))
		})
	})

	Context("with streaming enabled", func() {
		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIStreamResponse(w, "Hello", " world", "!")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})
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

		It("surfaces token usage on the final streamed response", func() {
			usage, err := collectUsage(model, true)
			Expect(err).NotTo(HaveOccurred())
			Expect(usage).NotTo(BeNil())
			Expect(usage.PromptTokenCount).To(Equal(int32(5)))
			Expect(usage.CandidatesTokenCount).To(Equal(int32(3)))
			Expect(captured["stream_options"]).To(HaveKeyWithValue("include_usage", true))
		})

		It("carries the server's timings on the final streamed response", func() {
			responses, err := collectResponses(model, userRequest("Hello"), true)

			Expect(err).NotTo(HaveOccurred())
			final := responses[len(responses)-1]
			Expect(final.CustomMetadata).To(HaveKeyWithValue("timings", map[string]any{"prompt_n": 5.0, "predicted_n": 3.0, "predicted_per_second": 40.5}))
			Expect(responses[0].CustomMetadata).To(BeNil())
		})

		It("surfaces a stream that closes before the model finishes as an error, not a short answer", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"},\"finish_reason\":null}]}\n\n")
			})

			_, err := generate(model, "Hello", true)

			Expect(err).To(MatchError("llama.cpp stream ended before the answer was complete"))
		})

		It("surfaces a data line that is not a chunk as an error, not a shorter answer", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, "data: not a chunk\n\n")
				writeOpenAIStreamResponse(w, "Hello", " world")
			})

			_, err := generate(model, "Hello", true)

			Expect(err).To(MatchError(ContainSubstring("llama.cpp stream failed")))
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
			server.Config.Handler = cutOffMidStream("data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")

			_, err := generate(model, "Hello", true)

			Expect(err).To(MatchError(ContainSubstring("stream")))
		})

		It("streams plain spaces where the model writes no-break ones", func() {
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeOpenAIStreamResponse(w, "Dr. Quigley's", " Marina")
			})

			var streamed string
			for resp, err := range model.GenerateContent(context.Background(), userRequest("Hello"), true) {
				Expect(err).NotTo(HaveOccurred())
				if resp.Partial {
					streamed += llm.ExtractText(resp.Content)
				}
			}

			Expect(streamed).To(Equal("Dr. Quigley's Marina"))
		})
	})

	Context("with tool calling", func() {
		It("includes tool declarations in the request to the LLM", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIResponse(w, "No tools needed")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

			_, err := collectText(model, weatherRequest("What is the weather?"), false)

			Expect(err).NotTo(HaveOccurred())
			tools := captured["tools"].([]any)
			Expect(tools).To(HaveLen(1))
			fn := tools[0].(map[string]any)["function"].(map[string]any)
			Expect(fn["name"]).To(Equal("get_weather"))
		})

		It("sends a declaration's raw JSON schema untouched, enums and all", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIResponse(w, "No tools needed")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})
			schema := map[string]any{"type": "object", "properties": map[string]any{"location": map[string]any{"type": "string", "enum": []any{"Chicago", "Paris"}}}, "required": []any{"location"}}
			req := userRequest("What is the weather?")
			req.Config = &genai.GenerateContentConfig{Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{{
				Name: "get_weather", Description: "Weather now", ParametersJsonSchema: schema,
			}}}}}

			_, err := collectText(model, req, false)

			Expect(err).NotTo(HaveOccurred())
			fn := captured["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)
			Expect(fn["parameters"]).To(Equal(schema))
			Expect(fn["description"]).To(Equal("Weather now"))
		})

		Context("when the request requires a tool call", func() {
			It("constrains the reply to one call of a declared tool, since required alone lets the model talk first", func() {
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					capture(w, r)
					writeOpenAIResponse(w, `{"name":"get_weather","arguments":{"location":"Chicago"}}`)
				}))
				model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

				_, err := collectText(model, requiredWeatherRequest("What is the weather?"), false)

				Expect(err).NotTo(HaveOccurred())
				Expect(captured).NotTo(HaveKey("tool_choice"))
				Expect(captured).To(HaveKey("tools"))
				Expect(captured).To(HaveKeyWithValue("reasoning_budget_tokens", BeEquivalentTo(0)))
				Expect(captured["response_format"]).To(Equal(map[string]any{
					"type": "json_schema",
					"json_schema": map[string]any{
						"name": "tool_call",
						"schema": map[string]any{"anyOf": []any{map[string]any{
							"type": "object",
							"properties": map[string]any{
								"name": map[string]any{"const": "get_weather"},
								"arguments": map[string]any{
									"type":       "object",
									"properties": map[string]any{"location": map[string]any{"type": "string"}},
									"required":   []any{"location"},
								},
							},
							"required": []any{"name", "arguments"},
						}}},
					},
				}))
			})

			It("returns the constrained reply as a FunctionCall part", func() {
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					writeOpenAIResponse(w, `{"name":"get_weather","arguments":{"location":"Chicago"}}`)
				}))
				model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

				responses, err := collectResponses(model, requiredWeatherRequest("What is the weather?"), false)

				Expect(err).NotTo(HaveOccurred())
				Expect(responses).To(HaveLen(1))
				Expect(responses[0].Content.Parts).To(HaveLen(1))
				call := responses[0].Content.Parts[0].FunctionCall
				Expect(call).NotTo(BeNil())
				Expect(call.ID).To(HavePrefix("call_"))
				Expect(call.Name).To(Equal("get_weather"))
				Expect(call.Args).To(Equal(map[string]any{"location": "Chicago"}))
			})

			It("streams no JSON as answer text, ending with the FunctionCall part", func() {
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					writeOpenAIStreamResponse(w, `{\"name\":\"get_weather\",`, `\"arguments\":{\"location\":\"Chicago\"}}`)
				}))
				model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

				responses, err := collectResponses(model, requiredWeatherRequest("What is the weather?"), true)

				Expect(err).NotTo(HaveOccurred())
				Expect(responses).To(HaveLen(1))
				Expect(responses[0].Partial).To(BeFalse())
				Expect(responses[0].Content.Parts[0].FunctionCall.Args).To(Equal(map[string]any{"location": "Chicago"}))
			})

			It("surfaces a reply that is not a call of a declared tool as an error", func() {
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					writeOpenAIResponse(w, "Hello! How can I help?")
				}))
				model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

				_, err := collectResponses(model, requiredWeatherRequest("What is the weather?"), false)

				Expect(err).To(MatchError(ContainSubstring("required tool call")))
			})

			It("surfaces a streamed reply that is not a call of a declared tool as an error", func() {
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					writeOpenAIStreamResponse(w, "Hello!", " How can I help?")
				}))
				model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

				responses, err := collectResponses(model, requiredWeatherRequest("What is the weather?"), true)

				Expect(err).To(MatchError(ContainSubstring("required tool call")))
				Expect(responses).To(BeEmpty())
			})
		})

		It("parses tool_calls from the LLM into FunctionCall parts", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeOpenAIToolCallResponse(w, "get_weather", `{"location":"Chicago"}`)
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

			fc := collectFunctionCall(model, userRequest("What is the weather?"), false)

			Expect(fc).NotTo(BeNil())
			Expect(fc.ID).To(Equal("call_123"))
			Expect(fc.Name).To(Equal("get_weather"))
			Expect(fc.Args).To(HaveKeyWithValue("location", "Chicago"))
		})

		It("parses streamed tool_calls into a final FunctionCall part", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeOpenAIStreamToolCallResponse(w, "get_weather", `{"location":"Chicago"}`)
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

			fc := collectFunctionCall(model, userRequest("What is the weather?"), true)

			Expect(fc).NotTo(BeNil())
			Expect(fc.ID).To(Equal("call_123"))
			Expect(fc.Name).To(Equal("get_weather"))
			Expect(fc.Args).To(HaveKeyWithValue("location", "Chicago"))
		})

		It("surfaces a call whose arguments are not JSON as an error, not a call with no arguments", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeOpenAIToolCallResponse(w, "get_weather", `{"location": `)
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

			_, err := collectText(model, userRequest("What is the weather?"), false)

			Expect(err).To(MatchError(`llama.cpp called get_weather with arguments that are not JSON: {"location": `))
		})

		It("surfaces a streamed call whose arguments are not JSON as an error", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeOpenAIStreamToolCallResponse(w, "get_weather", `{"location": `)
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

			_, err := collectText(model, userRequest("What is the weather?"), true)

			Expect(err).To(MatchError(`llama.cpp called get_weather with arguments that are not JSON: {"location": `))
		})

		It("converts FunctionResponse content back to the LLM", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIResponse(w, "It is sunny in Chicago")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

			text, err := generateWithFunctionResponse(model, "get_weather", map[string]any{"temp": 72})

			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(Equal("It is sunny in Chicago"))
			messages := captured["messages"].([]any)
			last := messages[len(messages)-1].(map[string]any)
			Expect(last["role"]).To(Equal("tool"))
		})
	})

	Context("with reasoning content", func() {
		It("returns non-streamed reasoning as a thought beside the answer, in one response", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeOpenAIResponseWithReasoning(w, "The answer is 42", "Let me think about the bilge")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model"})

			responses, err := collectResponses(model, userRequest("review this job"), false)

			Expect(err).NotTo(HaveOccurred())
			Expect(responses).To(HaveLen(1))
			Expect(responses[0].Content.Parts).To(Equal([]*genai.Part{
				{Text: "Let me think about the bilge", Thought: true},
				{Text: "The answer is 42"},
			}))
			Expect(string(responses[0].FinishReason)).To(Equal("stop"))
		})

		It("streams reasoning as thoughts and ends with the reasoning beside the answer", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeOpenAIStreamWithReasoning(w, "Let me think...", "The answer is 42")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", Thinking: llm.ThinkingMedium})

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
				writeOpenAIStreamWithReasoning(w, "Let me think...", "The answer is 42")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", Thinking: llm.ThinkingMedium})

			var seen []*genai.Part
			for resp, err := range model.GenerateContent(context.Background(), userRequest("What is the answer?"), true) {
				Expect(err).NotTo(HaveOccurred())
				seen = append(seen, resp.Content.Parts...)
				break
			}

			Expect(seen).To(Equal([]*genai.Part{{Text: "Let me think...", Thought: true}}))
		})
	})

	Context("with a thinking level", func() {
		It("asks the server to reason with that much effort", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIResponse(w, "{}")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", Thinking: llm.ThinkingHigh})

			_, err := generate(model, "hi", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(captured).To(HaveKeyWithValue("reasoning_effort", "high"))
			Expect(captured).NotTo(HaveKey("chat_template_kwargs"))
		})
	})

	Context("with thinking disabled", func() {
		It("tells the server not to think via chat_template_kwargs", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIResponse(w, "{}")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", Thinking: llm.ThinkingOff})

			_, err := generate(model, "hi", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(captured["chat_template_kwargs"]).To(HaveKeyWithValue("enable_thinking", false))
			Expect(captured).NotTo(HaveKey("reasoning_effort"))
		})

		It("asks gpt-oss, which always reasons, to reason as little as it can", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture(w, r)
				writeOpenAIResponse(w, "{}")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "gpt-oss-120b", Thinking: llm.ThinkingOff})

			_, err := generate(model, "hi", false)

			Expect(err).NotTo(HaveOccurred())
			Expect(captured).To(HaveKeyWithValue("reasoning_effort", "low"))
			Expect(captured).NotTo(HaveKey("chat_template_kwargs"))
		})

		It("streams only the answer, keeping the reasoning a model does anyway on the final response", func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeOpenAIStreamWithReasoning(w, "Let me think...", "The answer is 42")
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "gpt-oss-120b", Thinking: llm.ThinkingOff})

			responses, err := collectResponses(model, userRequest("Hello"), true)

			Expect(err).NotTo(HaveOccurred())
			Expect(responses[0].Content.Parts).To(Equal([]*genai.Part{{Text: "The answer is 42"}}))
			Expect(responses[len(responses)-1].Content.Parts).To(Equal([]*genai.Part{
				{Text: "Let me think...", Thought: true},
				{Text: "The answer is 42"},
			}))
		})
	})

	Context("Models", func() {
		var models http.HandlerFunc

		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				models(w, r)
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, APIKey: "sk-test", MaxRetries: new(0)})
		})

		It("lists the models the server routes, in the server's order", func() {
			var header, path string
			models = func(w http.ResponseWriter, r *http.Request) {
				header, path = r.Header.Get("Authorization"), r.URL.Path
				writeJSON(w, map[string]any{"object": "list", "data": []any{
					map[string]any{"id": "qwen", "object": "model", "owned_by": "llama-server"},
					map[string]any{"id": "gpt-oss", "object": "model", "owned_by": "llama-server"},
				}})
			}

			ids, err := model.Models(context.Background())

			Expect(err).NotTo(HaveOccurred())
			Expect(ids).To(Equal([]string{"qwen", "gpt-oss"}))
			Expect(path).To(Equal("/v1/models"))
			Expect(header).To(Equal("Bearer sk-test"))
		})

		It("surfaces a refused key as a status error", func() {
			models = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			}

			_, err := model.Models(context.Background())

			status, ok := errors.AsType[*llm.StatusError](err)
			Expect(ok).To(BeTrue(), err.Error())
			Expect(status.Status).To(Equal(401))
		})
	})

	Context("IsAvailable", func() {
		var models http.HandlerFunc

		BeforeEach(func() {
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				models(w, r)
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", APIKey: "sk-test", MaxRetries: new(0)})
		})

		It("is available when the server lists its models to the API key", func() {
			var header, path string
			models = func(w http.ResponseWriter, r *http.Request) {
				header, path = r.Header.Get("Authorization"), r.URL.Path
				writeJSON(w, map[string]any{"data": []any{}})
			}

			Expect(model.IsAvailable(context.Background())).To(BeTrue())
			Expect(path).To(Equal("/v1/models"))
			Expect(header).To(Equal("Bearer sk-test"))
		})

		It("is unavailable when the server refuses to list its models", func() {
			models = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			}

			Expect(model.IsAvailable(context.Background())).To(BeFalse())
		})

		It("is unavailable when the server cannot be reached", func() {
			server.Close()

			Expect(model.IsAvailable(context.Background())).To(BeFalse())
		})

		It("is unavailable at a base URL it cannot request", func() {
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: "::", Model: "test-model"})

			Expect(model.IsAvailable(context.Background())).To(BeFalse())
		})
	})

	Context("when the server never answers", func() {
		It("gives up with an error once the request runs out of time", func() {
			server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(time.Second):
				}
			}))
			model = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, Model: "test-model", Timeout: 50 * time.Millisecond})

			_, err := generate(model, "hi", false)

			Expect(err).To(MatchError(ContainSubstring("deadline exceeded")))
		})
	})
})
