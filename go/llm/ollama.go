package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type Ollama struct {
	baseURL     string
	modelName   string
	httpClient  *http.Client
	temperature float64
	maxTokens   int
	topP        float64
	topK        int
	thinking    ThinkingLevel
}

type OllamaConfig struct {
	BaseURL     string
	Model       string
	Temperature float64
	MaxTokens   int
	TopP        float64
	TopK        int
	Thinking    ThinkingLevel
	HTTPClient  *http.Client
}

func NewOllama(cfg OllamaConfig) *Ollama {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = ResilientHTTPClient()
	}
	return &Ollama{
		baseURL:     cfg.BaseURL,
		modelName:   cfg.Model,
		httpClient:  httpClient,
		temperature: cfg.Temperature,
		maxTokens:   cfg.MaxTokens,
		topP:        cfg.TopP,
		topK:        cfg.TopK,
		thinking:    cfg.Thinking,
	}
}

func (o *Ollama) think() any {
	if o.thinking.On() {
		return string(o.thinking)
	}
	return false
}

func (o *Ollama) options() *ollamaOptions {
	options := ollamaOptions{Temperature: o.temperature, TopP: o.topP, TopK: o.topK, NumPredict: o.maxTokens}
	if options == (ollamaOptions{}) {
		return nil
	}
	return &options
}

func (o *Ollama) Name() string {
	return o.modelName
}

func (o *Ollama) GenerateContent(ctx context.Context, req *adkmodel.LLMRequest, stream bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		ollamaReq := ollamaChatRequest{
			Model:    o.modelName,
			Messages: toOllamaMessages(req),
			Stream:   stream,
			Think:    o.think(),
			Options:  o.options(),
		}

		if req.Config != nil && len(req.Config.Tools) > 0 {
			ollamaReq.Tools = toOllamaTools(req.Config.Tools)
		}

		jsonBody, err := json.Marshal(ollamaReq)
		if err != nil {
			yield(nil, fmt.Errorf("failed to marshal request: %w", err))
			return
		}

		url := fmt.Sprintf("%s/api/chat", o.baseURL)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonBody))
		if err != nil {
			yield(nil, fmt.Errorf("failed to create request: %w", err))
			return
		}
		httpReq.Header.Set("Content-Type", "application/json")

		resp, err := o.httpClient.Do(httpReq)
		if err != nil {
			yield(nil, fmt.Errorf("ollama request to %q failed (model %q, stream=%t): %w", url, o.modelName, stream, err))
			return
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			yield(nil, fmt.Errorf("ollama returned status %d: %s", resp.StatusCode, string(body)))
			return
		}

		if stream {
			o.handleStreamResponse(resp, yield)
		} else {
			o.handleFullResponse(resp, yield)
		}
	}
}

func (o *Ollama) handleFullResponse(resp *http.Response, yield func(*adkmodel.LLMResponse, error) bool) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		yield(nil, fmt.Errorf("failed to read response: %w", err))
		return
	}

	var chatResp ollamaChatResponse
	if err := json.Unmarshal(body, &chatResp); err != nil {
		yield(nil, fmt.Errorf("failed to unmarshal response: %w", err))
		return
	}

	yield(ollamaFinalResponse(chatResp.Message.Thinking, chatResp.Message.Content, chatResp.Message.ToolCalls, chatResp), nil)
}

func ollamaFinalResponse(thinking, content string, toolCalls []ollamaToolCall, last ollamaChatResponse) *adkmodel.LLMResponse {
	return &adkmodel.LLMResponse{
		Content:       &genai.Content{Role: "model", Parts: append(thoughtParts(thinking), ollamaAnswerParts(content, toolCalls)...)},
		UsageMetadata: usageMetadata(last.PromptEvalCount, last.EvalCount),
		TurnComplete:  true,
	}
}

func ollamaAnswerParts(content string, toolCalls []ollamaToolCall) []*genai.Part {
	if len(toolCalls) == 0 {
		return []*genai.Part{{Text: content}}
	}
	var parts []*genai.Part
	for _, tc := range toolCalls {
		parts = append(parts, &genai.Part{
			FunctionCall: &genai.FunctionCall{Name: tc.Function.Name, Args: tc.Function.Arguments},
		})
	}
	return parts
}

func (o *Ollama) handleStreamResponse(resp *http.Response, yield func(*adkmodel.LLMResponse, error) bool) {
	var accumulated, thinking string
	var toolCalls []ollamaToolCall
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		var chunk ollamaChatResponse
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			continue
		}

		toolCalls = append(toolCalls, chunk.Message.ToolCalls...)
		thinking += chunk.Message.Thinking
		accumulated += chunk.Message.Content

		if chunk.Done {
			yield(ollamaFinalResponse(thinking, accumulated, toolCalls, chunk), nil)
			return
		}

		if chunk.Message.Thinking != "" && o.thinking.On() {
			if !yield(partialResponse(thoughtParts(chunk.Message.Thinking)), nil) {
				return
			}
		}

		if chunk.Message.Content != "" {
			if !yield(partialResponse([]*genai.Part{{Text: chunk.Message.Content}}), nil) {
				return
			}
		}
	}

	yield(nil, fmt.Errorf("ollama stream broke off before it was done: %v", scanner.Err()))
}

func (o *Ollama) IsAvailable(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/tags", o.baseURL), nil)
	if err != nil {
		return false
	}

	resp, err := o.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	return resp.StatusCode == http.StatusOK
}

type ollamaChatRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	Think    any             `json:"think"`
	Options  *ollamaOptions  `json:"options,omitempty"`
	Tools    []ollamaTool    `json:"tools,omitempty"`
}

type ollamaTool struct {
	Type     string         `json:"type"`
	Function ollamaFunction `json:"function"`
}

type ollamaFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

func toOllamaTools(tools []*genai.Tool) []ollamaTool {
	var converted []ollamaTool
	for _, tool := range tools {
		for _, fn := range tool.FunctionDeclarations {
			converted = append(converted, ollamaTool{Type: "function", Function: ollamaFunction{
				Name: fn.Name, Description: fn.Description, Parameters: convertSchema(fn.Parameters),
			}})
		}
	}
	return converted
}

type ollamaOptions struct {
	Temperature float64 `json:"temperature,omitempty"`
	TopP        float64 `json:"top_p,omitempty"`
	TopK        int     `json:"top_k,omitempty"`
	NumPredict  int     `json:"num_predict,omitempty"`
}

type ollamaMessage struct {
	Role      string              `json:"role"`
	Content   string              `json:"content,omitempty"`
	ToolCalls []ollamaReqToolCall `json:"tool_calls,omitempty"`
}

type ollamaReqToolCall struct {
	Function ollamaReqFunction `json:"function"`
}

type ollamaReqFunction struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

func toOllamaMessages(req *adkmodel.LLMRequest) []ollamaMessage {
	var converted []ollamaMessage
	if req.Config != nil && req.Config.SystemInstruction != nil {
		if system := ExtractText(req.Config.SystemInstruction); system != "" {
			converted = append(converted, ollamaMessage{Role: "system", Content: system})
		}
	}
	for _, content := range req.Contents {
		role := content.Role
		if role == "model" {
			role = "assistant"
		}
		for _, part := range content.Parts {
			if part.FunctionCall != nil {
				arguments := part.FunctionCall.Args
				if arguments == nil {
					arguments = map[string]any{}
				}
				converted = append(converted, ollamaMessage{Role: "assistant", ToolCalls: []ollamaReqToolCall{
					{Function: ollamaReqFunction{Name: part.FunctionCall.Name, Arguments: arguments}},
				}})
			}
			if part.FunctionResponse != nil {
				converted = append(converted, ollamaMessage{Role: "tool", Content: marshalArgs(part.FunctionResponse.Response)})
			}
		}
		if text := ExtractText(content); text != "" {
			converted = append(converted, ollamaMessage{Role: role, Content: text})
		}
	}
	return converted
}

type ollamaToolCall struct {
	Function struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	} `json:"function"`
}

type ollamaChatResponse struct {
	Message struct {
		Role      string           `json:"role"`
		Content   string           `json:"content"`
		Thinking  string           `json:"thinking,omitempty"`
		ToolCalls []ollamaToolCall `json:"tool_calls,omitempty"`
	} `json:"message"`
	Done            bool `json:"done"`
	PromptEvalCount int  `json:"prompt_eval_count,omitempty"`
	EvalCount       int  `json:"eval_count,omitempty"`
}
