package llm_test

import (
	"context"
	"errors"

	"github.com/cloudwalksolutions/llm-server/go/llm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

var _ = Describe("MockLLM", func() {
	var mock *llm.MockLLM

	BeforeEach(func() {
		mock = llm.NewMockLLM()
	})

	It("is named mock-llm", func() {
		Expect(mock.Name()).To(Equal("mock-llm"))
	})

	It("forgets a set error and text on Reset and answers with the default response again", func() {
		mock.SetText("391")
		mock.SetError(errors.New("LLM error"))

		mock.Reset()

		text, err := llm.GenerateText(context.Background(), mock, "", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal("mock response"))
	})

	It("yields the responses it was set, in order", func() {
		first := &adkmodel.LLMResponse{Content: &genai.Content{Role: "model", Parts: []*genai.Part{{Text: "one"}}}, Partial: true}
		second := &adkmodel.LLMResponse{Content: &genai.Content{Role: "model", Parts: []*genai.Part{{Text: "two"}}}, TurnComplete: true}
		mock.SetResponses(first, second)

		responses, err := collectResponses(mock, userRequest("hello"), true)

		Expect(err).NotTo(HaveOccurred())
		Expect(responses).To(Equal([]*adkmodel.LLMResponse{first, second}))
	})
})
