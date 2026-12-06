package llm_test

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudwalksolutions/llm-server/go/llm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/genai"
)

var _ = Describe("ExtractText", func() {
	It("returns empty string for nil content", func() {
		Expect(llm.ExtractText(nil)).To(BeEmpty())
	})

	It("concatenates text from multiple parts, skipping parts without text", func() {
		content := &genai.Content{Parts: []*genai.Part{{Text: "hello "}, {}, {Text: "world"}}}
		Expect(llm.ExtractText(content)).To(Equal("hello world"))
	})

	It("leaves the model's thoughts out of its answer", func() {
		content := &genai.Content{
			Parts: []*genai.Part{{Text: "17 times 23 is 391", Thought: true}, {Text: "391"}},
		}
		Expect(llm.ExtractText(content)).To(Equal("391"))
	})
})

var _ = Describe("GenerateText", func() {
	var mock *llm.MockLLM

	BeforeEach(func() {
		mock = llm.NewMockLLM()
	})

	It("returns error when LLM call fails", func() {
		mock.SetError(errors.New("LLM error"))
		_, err := llm.GenerateText(context.Background(), mock, "", "hello")
		Expect(err).To(MatchError(ContainSubstring("LLM error")))
	})

	It("surfaces a set error only once", func() {
		mock.SetError(errors.New("LLM error"))
		_, _ = llm.GenerateText(context.Background(), mock, "", "hello")

		text, err := llm.GenerateText(context.Background(), mock, "", "hello")

		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal("mock response"))
	})

	It("returns the text the mock was given, trimmed", func() {
		mock.SetText("  391 \n")
		text, err := llm.GenerateText(context.Background(), mock, "You are helpful", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal("391"))
	})

	It("returns an empty answer when the model yields nothing", func() {
		mock.SetResponses()

		text, err := llm.GenerateText(context.Background(), mock, "", "hello")

		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(BeEmpty())
	})
})

func asJSON(value any) map[string]any {
	data, err := json.Marshal(value)
	Expect(err).NotTo(HaveOccurred())
	var parsed map[string]any
	Expect(json.Unmarshal(data, &parsed)).To(Succeed())
	return parsed
}

var _ = Describe("ConvertTools", func() {
	parametersJSON := func(params *genai.Schema) string {
		tools := llm.ConvertTools([]*genai.Tool{{
			FunctionDeclarations: []*genai.FunctionDeclaration{{Name: "get_boat_types", Parameters: params}},
		}})
		data, err := json.Marshal(asJSON(tools[0])["function"].(map[string]any)["parameters"])
		Expect(err).NotTo(HaveOccurred())
		return string(data)
	}

	It("emits a conformant object schema with properties for an empty-arg tool", func() {
		Expect(parametersJSON(&genai.Schema{Type: genai.TypeObject})).To(MatchJSON(`{"type":"object","properties":{}}`))
	})

	It("emits a conformant object schema for a tool with nil params", func() {
		Expect(parametersJSON(nil)).To(MatchJSON(`{"type":"object","properties":{}}`))
	})

	It("keeps nested properties and required fields", func() {
		Expect(parametersJSON(weatherTool().FunctionDeclarations[0].Parameters)).To(
			MatchJSON(`{"type":"object","properties":{"location":{"type":"string"}},"required":["location"]}`))
	})
})

var _ = Describe("ConvertToChatMessages", func() {
	It("converts genai content to chat messages", func() {
		contents := []*genai.Content{
			{Role: "user", Parts: []*genai.Part{{Text: "hi"}}},
			{Role: "model", Parts: []*genai.Part{{Text: "hello"}}},
		}

		messages := llm.ConvertToChatMessages(contents)

		Expect(messages).To(HaveLen(2))
		Expect(asJSON(messages[0])).To(Equal(map[string]any{"role": "user", "content": "hi"}))
		Expect(asJSON(messages[1])).To(Equal(map[string]any{"role": "assistant", "content": "hello"}))
	})

	It("sends the model's earlier reasoning back with the tool call it led to", func() {
		contents := []*genai.Content{
			{Role: "user", Parts: []*genai.Part{{Text: "What is the weather in Chicago?"}}},
			{Role: "model", Parts: []*genai.Part{
				{Text: "I should look the weather up.", Thought: true},
				genai.NewPartFromFunctionCall("get_weather", map[string]any{"location": "Chicago"}),
			}},
		}

		messages := llm.ConvertToChatMessages(contents)

		Expect(messages).To(HaveLen(2))
		call := asJSON(messages[1])
		Expect(call["reasoning_content"]).To(Equal("I should look the weather up."))
		Expect(call).NotTo(HaveKey("content"))
		calls := call["tool_calls"].([]any)
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].(map[string]any)["function"].(map[string]any)["arguments"]).To(Equal(`{"location":"Chicago"}`))
	})

	It("skips content with empty text", func() {
		contents := []*genai.Content{
			{Role: "user", Parts: []*genai.Part{{Text: "hi"}}},
			{Role: "model", Parts: []*genai.Part{{}}},
		}

		Expect(llm.ConvertToChatMessages(contents)).To(HaveLen(1))
	})

	It("returns nil for empty input", func() {
		Expect(llm.ConvertToChatMessages(nil)).To(BeNil())
	})
})
