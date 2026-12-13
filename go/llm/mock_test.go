package llm_test

import (
	"context"
	"errors"
	"time"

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

	It("forgets a set error, text and delay on Reset and answers with the default response again", func() {
		mock.SetText("391")
		mock.SetError(errors.New("LLM error"))
		mock.SetDelay(time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		mock.Reset()

		text, err := llm.GenerateText(ctx, mock, "", "hello")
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

	It("answers each call with the next turn and repeats the last", func() {
		said := func(text string) []*adkmodel.LLMResponse {
			return []*adkmodel.LLMResponse{{Content: &genai.Content{Role: "model", Parts: []*genai.Part{{Text: text}}}, TurnComplete: true}}
		}
		mock.SetTurns(said("searching"), said("still searching"), said("found it"))

		var replies []string
		for range 4 {
			text, err := llm.GenerateText(context.Background(), mock, "", "hello")
			Expect(err).NotTo(HaveOccurred())
			replies = append(replies, text)
		}

		Expect(replies).To(Equal([]string{"searching", "still searching", "found it", "found it"}))
	})

	It("answers with the default response when it was set no turns", func() {
		mock.SetTurns()

		text, err := llm.GenerateText(context.Background(), mock, "", "hello")

		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal("mock response"))
	})

	It("never answers a call whose context is already cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		for range 20 {
			_, err := llm.GenerateText(ctx, mock, "", "hello")

			Expect(err).To(MatchError(context.Canceled))
		}
	})

	It("stays quiet for the delay it was given before answering", func() {
		mock.SetDelay(time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		_, err := llm.GenerateText(ctx, mock, "", "hello")

		Expect(err).To(MatchError(context.DeadlineExceeded))
	})
})
