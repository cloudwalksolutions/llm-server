package llm

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

const defaultLlamaCppTimeout = 2 * time.Minute

type LlamaCpp struct {
	baseURL     string
	modelName   string
	apiKey      string
	httpClient  *http.Client
	temperature float64
	maxTokens   int
	topP        float64
	thinking    ThinkingLevel
	timeout     time.Duration
}

type LlamaCppConfig struct {
	BaseURL     string
	Model       string
	APIKey      string
	Temperature float64
	MaxTokens   int
	TopP        float64
	Thinking    ThinkingLevel
	HTTPClient  *http.Client
	Timeout     time.Duration
}

func NewLlamaCpp(cfg LlamaCppConfig) *LlamaCpp {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = ResilientHTTPClient()
	}
	return &LlamaCpp{
		baseURL:     cfg.BaseURL,
		modelName:   cfg.Model,
		apiKey:      cfg.APIKey,
		httpClient:  httpClient,
		temperature: cfg.Temperature,
		maxTokens:   cfg.MaxTokens,
		topP:        cfg.TopP,
		thinking:    cfg.Thinking,
		timeout:     cmp.Or(cfg.Timeout, defaultLlamaCppTimeout),
	}
}

func (l *LlamaCpp) Name() string {
	return l.modelName
}

func (l *LlamaCpp) GenerateContent(ctx context.Context, req *adkmodel.LLMRequest, stream bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		ctx, cancel := context.WithTimeout(ctx, l.timeout)
		defer cancel()

		chatReq := openAIChatRequest{
			Model:       l.modelName,
			Messages:    withSystemInstruction(ConvertToChatMessages(req.Contents), req),
			Stream:      stream,
			Temperature: l.temperature,
			TopP:        l.topP,
		}

		if stream {
			chatReq.StreamOptions = &streamOptions{IncludeUsage: true}
		}

		if req.Config != nil && len(req.Config.Tools) > 0 {
			chatReq.Tools = ConvertTools(req.Config.Tools)
			chooseTools(&chatReq, req.Config.ToolConfig)
		}

		if l.maxTokens > 0 {
			chatReq.MaxTokens = l.maxTokens
		}

		if l.thinking.On() {
			chatReq.ReasoningEffort = string(l.thinking)
		} else {
			thinkingOffFor(l.modelName)(&chatReq)
		}

		jsonBody, err := json.Marshal(chatReq)
		if err != nil {
			yield(nil, fmt.Errorf("failed to marshal request: %w", err))
			return
		}

		url := fmt.Sprintf("%s/v1/chat/completions", l.baseURL)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonBody))
		if err != nil {
			yield(nil, fmt.Errorf("failed to create request: %w", err))
			return
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if l.apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+l.apiKey)
		}

		resp, err := l.httpClient.Do(httpReq)
		if err != nil {
			yield(nil, fmt.Errorf("llama.cpp request to %q failed (model %q, stream=%t): %w", url, l.modelName, stream, err))
			return
		}
		defer func() { _ = resp.Body.Close() }()

		if stream {
			l.handleStreamResponse(resp, yield)
		} else {
			l.handleFullResponse(resp, yield)
		}
	}
}

func (l *LlamaCpp) handleFullResponse(resp *http.Response, yield func(*adkmodel.LLMResponse, error) bool) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		yield(nil, fmt.Errorf("failed to read response: %w", err))
		return
	}

	if resp.StatusCode != http.StatusOK {
		yield(nil, fmt.Errorf("llama.cpp returned status %d: %s", resp.StatusCode, string(body)))
		return
	}

	var chatResp openAIChatResponse
	if err := json.Unmarshal(body, &chatResp); err != nil {
		yield(nil, fmt.Errorf("failed to unmarshal response: %w", err))
		return
	}

	if len(chatResp.Choices) == 0 {
		yield(nil, fmt.Errorf("llama.cpp returned no choices"))
		return
	}

	msg := chatResp.Choices[0].Message
	finishReason := genai.FinishReason(chatResp.Choices[0].FinishReason)
	usage := usageMetadata(chatResp.Usage.PromptTokens, chatResp.Usage.CompletionTokens)
	parts := thoughtParts(msg.ReasoningContent)

	if len(msg.ToolCalls) > 0 {
		for _, tc := range msg.ToolCalls {
			var args map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			parts = append(parts, &genai.Part{
				FunctionCall: &genai.FunctionCall{
					ID:   tc.ID,
					Name: tc.Function.Name,
					Args: args,
				},
			})
		}
		yield(&adkmodel.LLMResponse{
			Content:       &genai.Content{Role: "model", Parts: parts},
			UsageMetadata: usage,
			FinishReason:  finishReason,
			TurnComplete:  true,
		}, nil)
		return
	}

	yield(&adkmodel.LLMResponse{
		Content: &genai.Content{
			Role:  "model",
			Parts: append(parts, &genai.Part{Text: plainSpaces.Replace(msg.Content)}),
		},
		UsageMetadata: usage,
		FinishReason:  finishReason,
		TurnComplete:  true,
	}, nil)
}

var toolChoices = map[genai.FunctionCallingConfigMode]func(*openAIChatRequest){
	genai.FunctionCallingConfigModeAny: func(req *openAIChatRequest) {
		req.ToolChoice = "required"
		req.ReasoningBudgetTokens = new(int)
	},
}

func chooseTools(req *openAIChatRequest, config *genai.ToolConfig) {
	if config == nil || config.FunctionCallingConfig == nil {
		return
	}
	if choose, ok := toolChoices[config.FunctionCallingConfig.Mode]; ok {
		choose(req)
	}
}

type modelFamily struct {
	matches     func(model string) bool
	thinkingOff func(req *openAIChatRequest)
}

var modelFamilies = []modelFamily{
	{
		matches:     func(model string) bool { return strings.HasPrefix(model, "gpt-oss") },
		thinkingOff: func(req *openAIChatRequest) { req.ReasoningEffort = string(ThinkingLow) },
	},
}

func thinkingOffFor(model string) func(*openAIChatRequest) {
	for _, family := range modelFamilies {
		if family.matches(model) {
			return family.thinkingOff
		}
	}
	return func(req *openAIChatRequest) { req.ChatTemplateKwargs = map[string]any{"enable_thinking": false} }
}

var plainSpaces = strings.NewReplacer(" ", " ", " ", " ")

func (l *LlamaCpp) handleStreamResponse(resp *http.Response, yield func(*adkmodel.LLMResponse, error) bool) {
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		yield(nil, fmt.Errorf("llama.cpp returned status %d: %s", resp.StatusCode, string(body)))
		return
	}

	var accumulated, reasoning string
	var usage *genai.GenerateContentResponseUsageMetadata
	toolCalls := newToolCallAccumulator()
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
			continue
		}

		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk); err != nil {
			continue
		}

		if chunk.Usage != nil {
			usage = usageMetadata(chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens)
		}

		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta
		toolCalls.add(delta.ToolCalls)

		reasoning += delta.ReasoningContent
		if delta.ReasoningContent != "" && l.thinking.On() {
			if !yield(partialResponse(thoughtParts(delta.ReasoningContent)), nil) {
				return
			}
		}

		if delta.Content != "" {
			content := plainSpaces.Replace(delta.Content)
			accumulated += content
			if !yield(partialResponse([]*genai.Part{{Text: content}}), nil) {
				return
			}
		}
	}

	if err := scanner.Err(); err != nil {
		yield(nil, fmt.Errorf("llama.cpp stream broke off: %w", err))
		return
	}

	yield(finalStreamResponse(reasoning, accumulated, toolCalls.parts(), usage), nil)
}

func partialResponse(parts []*genai.Part) *adkmodel.LLMResponse {
	return &adkmodel.LLMResponse{
		Content:      &genai.Content{Role: "model", Parts: parts},
		TurnComplete: false,
		Partial:      true,
	}
}

func finalStreamResponse(reasoning, accumulated string, toolCallParts []*genai.Part, usage *genai.GenerateContentResponseUsageMetadata) *adkmodel.LLMResponse {
	answer := toolCallParts
	if len(answer) == 0 {
		answer = []*genai.Part{{Text: accumulated}}
	}
	return &adkmodel.LLMResponse{
		Content:       &genai.Content{Role: "model", Parts: append(thoughtParts(reasoning), answer...)},
		UsageMetadata: usage,
		TurnComplete:  true,
		Partial:       false,
	}
}

func (l *LlamaCpp) IsAvailable(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/v1/models", l.baseURL), nil)
	if err != nil {
		return false
	}
	if l.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+l.apiKey)
	}

	resp, err := l.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	return resp.StatusCode == http.StatusOK
}

type openAIChatRequest struct {
	Model                 string         `json:"model"`
	Messages              []ChatMessage  `json:"messages"`
	Stream                bool           `json:"stream"`
	StreamOptions         *streamOptions `json:"stream_options,omitempty"`
	Temperature           float64        `json:"temperature,omitempty"`
	TopP                  float64        `json:"top_p,omitempty"`
	MaxTokens             int            `json:"max_tokens,omitempty"`
	Tools                 []OpenAITool   `json:"tools,omitempty"`
	ToolChoice            string         `json:"tool_choice,omitempty"`
	ReasoningBudgetTokens *int           `json:"reasoning_budget_tokens,omitempty"`
	ChatTemplateKwargs    map[string]any `json:"chat_template_kwargs,omitempty"`
	ReasoningEffort       string         `json:"reasoning_effort,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type openAIChatResponse struct {
	Choices []struct {
		Message struct {
			Role             string     `json:"role"`
			Content          string     `json:"content"`
			ReasoningContent string     `json:"reasoning_content"`
			ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage openAIUsage `json:"usage"`
}

type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string                 `json:"content"`
			ReasoningContent string                 `json:"reasoning_content"`
			ToolCalls        []openAIStreamToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage"`
}

type openAIStreamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type toolCallAccumulator struct {
	order   []int
	byIndex map[int]*accumulatingToolCall
}

type accumulatingToolCall struct {
	id        string
	name      string
	arguments strings.Builder
}

func newToolCallAccumulator() *toolCallAccumulator {
	return &toolCallAccumulator{byIndex: map[int]*accumulatingToolCall{}}
}

func (t *toolCallAccumulator) add(fragments []openAIStreamToolCall) {
	for _, fragment := range fragments {
		acc, ok := t.byIndex[fragment.Index]
		if !ok {
			acc = &accumulatingToolCall{}
			t.byIndex[fragment.Index] = acc
			t.order = append(t.order, fragment.Index)
		}
		if fragment.ID != "" {
			acc.id = fragment.ID
		}
		if fragment.Function.Name != "" {
			acc.name = fragment.Function.Name
		}
		acc.arguments.WriteString(fragment.Function.Arguments)
	}
}

func (t *toolCallAccumulator) parts() []*genai.Part {
	var parts []*genai.Part
	for _, index := range t.order {
		acc := t.byIndex[index]
		var args map[string]any
		_ = json.Unmarshal([]byte(acc.arguments.String()), &args)
		parts = append(parts, &genai.Part{
			FunctionCall: &genai.FunctionCall{ID: acc.id, Name: acc.name, Args: args},
		})
	}
	return parts
}
