package llm

import (
	"context"
	"iter"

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
	responses []*adkmodel.LLMResponse
	errors    []error
}

func NewMockLLM(responses ...*adkmodel.LLMResponse) *MockLLM {
	if len(responses) == 0 {
		responses = []*adkmodel.LLMResponse{defaultMockResponse}
	}
	return &MockLLM{responses: responses}
}

func (m *MockLLM) Reset() {
	m.responses = []*adkmodel.LLMResponse{defaultMockResponse}
	m.errors = nil
}

func (m *MockLLM) SetResponses(responses ...*adkmodel.LLMResponse) {
	m.responses = responses
}

func (m *MockLLM) SetText(text string) {
	m.responses = []*adkmodel.LLMResponse{{
		Content:      &genai.Content{Role: "model", Parts: []*genai.Part{{Text: text}}},
		TurnComplete: true,
	}}
	m.errors = nil
}

func (m *MockLLM) SetError(err error) {
	m.errors = []error{err}
}

func (m *MockLLM) Name() string {
	return "mock-llm"
}

func (m *MockLLM) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		if len(m.errors) > 0 {
			err := m.errors[0]
			m.errors = m.errors[1:]
			if !yield(nil, err) {
				return
			}
		}
		for _, resp := range m.responses {
			if !yield(resp, nil) {
				return
			}
		}
	}
}
