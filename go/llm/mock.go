package llm

import (
	"context"
	"iter"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

var defaultMockResponse = &adkmodel.LLMResponse{
	Content: &genai.Content{
		Role:  "model",
		Parts: []*genai.Part{{Text: "mock response"}},
	},
	TurnComplete: true,
}

type MockLLM struct {
	turns  [][]*adkmodel.LLMResponse
	delay  time.Duration
	errors []error
}

func NewMockLLM(responses ...*adkmodel.LLMResponse) *MockLLM {
	if len(responses) == 0 {
		responses = []*adkmodel.LLMResponse{defaultMockResponse}
	}
	return &MockLLM{turns: [][]*adkmodel.LLMResponse{responses}}
}

func (m *MockLLM) Reset() {
	m.SetTurns()
	m.delay = 0
	m.errors = nil
}

func (m *MockLLM) SetResponses(responses ...*adkmodel.LLMResponse) {
	m.SetTurns(responses)
}

// SetTurns answers each call with the next turn's responses, repeating the last turn once the others are used.
func (m *MockLLM) SetTurns(turns ...[]*adkmodel.LLMResponse) {
	if len(turns) == 0 {
		turns = [][]*adkmodel.LLMResponse{{defaultMockResponse}}
	}
	m.turns = turns
}

func (m *MockLLM) SetText(text string) {
	m.SetTurns([]*adkmodel.LLMResponse{{
		Content:      &genai.Content{Role: "model", Parts: []*genai.Part{{Text: text}}},
		TurnComplete: true,
	}})
	m.errors = nil
}

// SetDelay waits this long before answering each call, like a model that is slow to start.
func (m *MockLLM) SetDelay(delay time.Duration) {
	m.delay = delay
}

func (m *MockLLM) SetError(err error) {
	m.errors = []error{err}
}

func (m *MockLLM) Name() string {
	return "mock-llm"
}

func (m *MockLLM) GenerateContent(ctx context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		select {
		case <-ctx.Done():
		case <-time.After(m.delay):
		}
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}
		if len(m.errors) > 0 {
			err := m.errors[0]
			m.errors = m.errors[1:]
			if !yield(nil, err) {
				return
			}
		}
		turn := m.turns[0]
		if len(m.turns) > 1 {
			m.turns = m.turns[1:]
		}
		for _, resp := range turn {
			if !yield(resp, nil) {
				return
			}
		}
	}
}
