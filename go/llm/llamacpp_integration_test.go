package llm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/cloudwalksolutions/llm-server/go/llm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func describeParts(parts []*genai.Part) string {
	var described []string
	for _, part := range parts {
		switch {
		case part.FunctionCall != nil:
			described = append(described, fmt.Sprintf("call %s(%v)", part.FunctionCall.Name, part.FunctionCall.Args))
		case part.Thought:
			described = append(described, fmt.Sprintf("thought %d chars ending %q", len(part.Text), tail(part.Text)))
		default:
			described = append(described, fmt.Sprintf("text %d chars ending %q", len(part.Text), tail(part.Text)))
		}
	}
	return strings.Join(described, "; ")
}

func tail(text string) string {
	return text[max(0, len(text)-200):]
}

var _ = Describe("LlamaCpp against the live server", func() {
	var live func(thinking llm.ThinkingLevel) *llm.LlamaCpp

	BeforeEach(func() {
		if os.Getenv("LLAMACPP_API_KEY") == "" {
			Skip("LLAMACPP_API_KEY not set")
		}
		live = func(thinking llm.ThinkingLevel) *llm.LlamaCpp {
			return llm.NewLlamaCpp(llm.LlamaCppConfig{
				BaseURL:   os.Getenv("LLAMACPP_BASE_URL"),
				Model:     os.Getenv("LLAMACPP_MODEL"),
				APIKey:    os.Getenv("LLAMACPP_API_KEY"),
				MaxTokens: 4096,
				Thinking:  thinking,
			})
		}
	})

	It("generates a text response", func() {
		text, err := generate(live(""), "Say hello", false)

		Expect(err).NotTo(HaveOccurred())
		Expect(text).NotTo(BeEmpty())
	})

	It("transcribes the recording in the fixtures through the router", func() {
		transcript, err := live("").Transcribe(context.Background(), llm.TranscribeRequest{Path: "../../tests/fixtures/audio/jfk.wav", Format: "verbose_json"})

		Expect(err).NotTo(HaveOccurred())
		Expect(strings.ToLower(transcript.Text)).To(ContainSubstring("ask not what your country can do for you"))
		Expect(transcript.Body).To(ContainSubstring(`"segments"`))
	})

	It("returns parseable JSON when thinking is disabled", func() {
		text, err := generate(live(llm.ThinkingOff), `Reply with ONLY this JSON, no other text: {"ok": true}`, false)

		Expect(err).NotTo(HaveOccurred())
		var out map[string]any
		Expect(json.Unmarshal([]byte(text), &out)).To(Succeed())
	})

	It("answers with the answer, never the reasoning behind it", func() {
		text, err := llm.GenerateText(context.Background(), live(llm.ThinkingLow), "", "What is 17 times 23? Reply with only the number.")

		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal("391"))
	})

	It("rejects an invalid api key", func() {
		bad := llm.NewLlamaCpp(llm.LlamaCppConfig{
			BaseURL: os.Getenv("LLAMACPP_BASE_URL"),
			Model:   os.Getenv("LLAMACPP_MODEL"),
			APIKey:  "invalid-api-key",
		})

		_, err := generate(bad, "Say hello", false)

		Expect(err).To(HaveOccurred())
	})

	It("calls a tool when given a function declaration", func() {
		fc := collectFunctionCall(live(""), weatherRequest("What is the weather in Chicago?"), false)

		Expect(fc).NotTo(BeNil())
		Expect(fc.Name).To(Equal("get_weather"))
		Expect(fc.Args).To(HaveKey("location"))
	})

	It("calls a tool when the turn requires one, even if it would rather answer", func() {
		var reply *adkmodel.LLMResponse
		for resp, err := range live("").GenerateContent(context.Background(), requiredWeatherRequest("Say hello to me."), false) {
			Expect(err).NotTo(HaveOccurred())
			reply = resp
		}

		Expect(reply.Content.Parts).To(ContainElement(HaveField("FunctionCall.Name", "get_weather")),
			"finish reason %q, reply %s", reply.FinishReason, describeParts(reply.Content.Parts))
	})

	It("answers from a tool's result after its own reasoning is sent back", func() {
		reasoning := live(llm.ThinkingMedium)
		question := &genai.Content{Role: "user", Parts: []*genai.Part{{Text: "What is the weather in Chicago?"}}}
		tools := &genai.GenerateContentConfig{Tools: []*genai.Tool{weatherTool()}}

		var called *genai.Content
		for resp, err := range reasoning.GenerateContent(context.Background(), &adkmodel.LLMRequest{Contents: []*genai.Content{question}, Config: tools}, false) {
			Expect(err).NotTo(HaveOccurred())
			called = resp.Content
		}
		var call *genai.FunctionCall
		for _, part := range called.Parts {
			if part.FunctionCall != nil {
				call = part.FunctionCall
			}
		}
		Expect(call).NotTo(BeNil())

		result := &genai.Content{Role: "user", Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
			ID: call.ID, Name: call.Name, Response: map[string]any{"forecast": "snowing, 12 degrees"},
		}}}}
		var answer string
		for resp, err := range reasoning.GenerateContent(context.Background(), &adkmodel.LLMRequest{Contents: []*genai.Content{question, called, result}, Config: tools}, false) {
			Expect(err).NotTo(HaveOccurred())
			answer = llm.ExtractText(resp.Content)
		}

		Expect(strings.ToLower(answer)).To(ContainSubstring("snow"))
	})

	It("calls a tool over a streamed response", func() {
		fc := collectFunctionCall(live(""), weatherRequest("What is the weather in Chicago?"), true)

		Expect(fc).NotTo(BeNil())
		Expect(fc.Name).To(Equal("get_weather"))
		Expect(fc.Args).To(HaveKey("location"))
	})
})
