package llm_test

import (
	"context"
	"os"

	"github.com/cloudwalksolutions/llm-server/go/llm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	tcollama "github.com/testcontainers/testcontainers-go/modules/ollama"
)

const ollamaTestModel = "qwen2.5:3b"

var _ = Describe("Ollama against a live server", Ordered, func() {
	var (
		container *tcollama.OllamaContainer
		model     *llm.Ollama
	)

	BeforeAll(func() {
		if os.Getenv("USE_OLLAMA") != "true" {
			Skip("USE_OLLAMA not enabled")
		}

		var baseURL string
		var err error
		container, baseURL, err = startOllama(context.Background(), ollamaTestModel)
		Expect(err).NotTo(HaveOccurred())

		model = llm.NewOllama(llm.OllamaConfig{BaseURL: baseURL, Model: ollamaTestModel})
	})

	AfterAll(func() {
		stopOllama(container)
	})

	It("generates a text response", func() {
		text, err := generate(model, "Say hello", false)

		Expect(err).NotTo(HaveOccurred())
		Expect(text).NotTo(BeEmpty())
	})

	It("calls a tool when given a function declaration", func() {
		fc := collectFunctionCall(model, weatherRequest("What is the weather in Chicago?"), false)

		Expect(fc).NotTo(BeNil())
		Expect(fc.Name).To(Equal("get_weather"))
		Expect(fc.Args).To(HaveKey("location"))
	})

	It("calls a tool over a streamed response", func() {
		fc := collectFunctionCall(model, weatherRequest("What is the weather in Chicago?"), true)

		Expect(fc).NotTo(BeNil())
		Expect(fc.Name).To(Equal("get_weather"))
		Expect(fc.Args).To(HaveKey("location"))
	})

	It("accepts a request carrying a prior tool call and returns a final answer", func() {
		text, err := generateWithFunctionResponse(model, "get_weather", map[string]any{"temperature": 72})

		Expect(err).NotTo(HaveOccurred())
		Expect(text).NotTo(BeEmpty())
	})
})
