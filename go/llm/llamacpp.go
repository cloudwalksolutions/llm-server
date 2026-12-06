package llm

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/respjson"
	"github.com/openai/openai-go/v4/shared"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

const (
	defaultLlamaCppTimeout = 2 * time.Minute
	defaultLlamaCppRetries = 5
)

type LlamaCpp struct {
	client      openai.Client
	modelName   string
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
	MaxRetries  *int
}

func NewLlamaCpp(cfg LlamaCppConfig) *LlamaCpp {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	retries := defaultLlamaCppRetries
	if cfg.MaxRetries != nil {
		retries = *cfg.MaxRetries
	}
	return &LlamaCpp{
		client: openai.NewClient(
			option.WithBaseURL(strings.TrimRight(cfg.BaseURL, "/")+"/v1"),
			option.WithAPIKey(cfg.APIKey),
			option.WithHTTPClient(httpClient),
			option.WithMaxRetries(retries),
			option.WithUnsafeAllowHTTP(),
		),
		modelName:   cfg.Model,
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

		params, opts := l.params(req, stream)
		forced := requiresToolCall(req.Config)
		if stream {
			l.streamed(ctx, params, opts, forced, yield)
		} else {
			l.complete(ctx, params, opts, forced, yield)
		}
	}
}

func (l *LlamaCpp) params(req *adkmodel.LLMRequest, stream bool) (openai.ChatCompletionNewParams, []option.RequestOption) {
	params := openai.ChatCompletionNewParams{
		Model:    l.modelName,
		Messages: withSystemInstruction(ConvertToChatMessages(req.Contents), req),
	}
	var opts []option.RequestOption
	if stream {
		params.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)}
	}
	if l.temperature != 0 {
		params.Temperature = openai.Float(l.temperature)
	}
	if l.topP != 0 {
		params.TopP = openai.Float(l.topP)
	}
	if l.maxTokens > 0 {
		params.MaxTokens = openai.Int(int64(l.maxTokens))
	}
	if req.Config != nil && len(req.Config.Tools) > 0 {
		params.Tools = ConvertTools(req.Config.Tools)
	}
	if requiresToolCall(req.Config) {
		params.ResponseFormat = toolCallFormat(params.Tools)
		opts = append(opts, option.WithJSONSet("reasoning_budget_tokens", 0))
	}
	if l.thinking.On() {
		params.ReasoningEffort = shared.ReasoningEffort(l.thinking)
	} else {
		opts = append(opts, thinkingOffFor(l.modelName)(&params)...)
	}
	return params, opts
}

func (l *LlamaCpp) complete(ctx context.Context, params openai.ChatCompletionNewParams, opts []option.RequestOption, forced bool, yield func(*adkmodel.LLMResponse, error) bool) {
	completion, err := l.client.Chat.Completions.New(ctx, params, opts...)
	if err != nil {
		yield(nil, failed("request", err))
		return
	}
	if len(completion.Choices) == 0 {
		yield(nil, errors.New("llama.cpp returned no choices"))
		return
	}

	choice := completion.Choices[0]
	toolCalls, err := callParts(choice.Message.ToolCalls)
	if err != nil {
		yield(nil, err)
		return
	}
	answer, err := answerParts(plainSpaces.Replace(choice.Message.Content), toolCalls, forced)
	if err != nil {
		yield(nil, err)
		return
	}

	yield(&adkmodel.LLMResponse{
		Content:        &genai.Content{Role: "model", Parts: append(thoughtParts(extraString(choice.Message.JSON.ExtraFields, "reasoning_content")), answer...)},
		UsageMetadata:  usageMetadata(int(completion.Usage.PromptTokens), int(completion.Usage.CompletionTokens)),
		CustomMetadata: timingsOf(completion.JSON.ExtraFields),
		FinishReason:   genai.FinishReason(choice.FinishReason),
		TurnComplete:   true,
	}, nil)
}

func timingsOf(fields map[string]respjson.Field) map[string]any {
	var timings map[string]any
	_ = json.Unmarshal([]byte(fields["timings"].Raw()), &timings)
	if timings == nil {
		return nil
	}
	return map[string]any{"timings": timings}
}

func (l *LlamaCpp) streamed(ctx context.Context, params openai.ChatCompletionNewParams, opts []option.RequestOption, forced bool, yield func(*adkmodel.LLMResponse, error) bool) {
	stream := l.client.Chat.Completions.NewStreaming(ctx, params, opts...)
	defer func() { _ = stream.Close() }()

	var accumulator openai.ChatCompletionAccumulator
	var accumulated, reasoning string
	var usage *genai.GenerateContentResponseUsageMetadata
	var metadata map[string]any
	for stream.Next() {
		chunk := stream.Current()
		accumulator.AddChunk(chunk)
		if chunk.JSON.Usage.Valid() {
			usage = usageMetadata(int(chunk.Usage.PromptTokens), int(chunk.Usage.CompletionTokens))
		}
		if timings := timingsOf(chunk.JSON.ExtraFields); timings != nil {
			metadata = timings
		}
		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta
		if thought := extraString(delta.JSON.ExtraFields, "reasoning_content"); thought != "" {
			reasoning += thought
			if l.thinking.On() && !yield(partialResponse(thoughtParts(thought)), nil) {
				return
			}
		}
		if delta.Content != "" {
			content := plainSpaces.Replace(delta.Content)
			accumulated += content
			if !forced && !yield(partialResponse([]*genai.Part{{Text: content}}), nil) {
				return
			}
		}
	}
	if err := stream.Err(); err != nil {
		yield(nil, failed("stream", err))
		return
	}
	if len(accumulator.Choices) == 0 || accumulator.Choices[0].FinishReason == "" {
		yield(nil, errors.New("llama.cpp stream ended before the answer was complete"))
		return
	}

	toolCalls, err := callParts(accumulator.Choices[0].Message.ToolCalls)
	if err != nil {
		yield(nil, err)
		return
	}
	answer, err := answerParts(accumulated, toolCalls, forced)
	if err != nil {
		yield(nil, err)
		return
	}
	final := finalStreamResponse(reasoning, answer, usage, metadata)
	final.FinishReason = genai.FinishReason(accumulator.Choices[0].FinishReason)
	yield(final, nil)
}

func failed(what string, err error) error {
	if apiErr, ok := errors.AsType[*openai.Error](err); ok {
		body, _ := io.ReadAll(apiErr.Response.Body)
		return &Error{StatusCode: apiErr.StatusCode, Body: string(body)}
	}
	return fmt.Errorf("llama.cpp %s failed: %w", what, err)
}

func extraString(fields map[string]respjson.Field, key string) string {
	var text string
	_ = json.Unmarshal([]byte(fields[key].Raw()), &text)
	return text
}

func callParts(calls []openai.ChatCompletionMessageToolCallUnion) ([]*genai.Part, error) {
	var parts []*genai.Part
	for _, call := range calls {
		args := map[string]any{}
		if call.Function.Arguments != "" {
			if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
				return nil, fmt.Errorf("llama.cpp called %s with arguments that are not JSON: %s", call.Function.Name, call.Function.Arguments)
			}
		}
		parts = append(parts, &genai.Part{FunctionCall: &genai.FunctionCall{ID: call.ID, Name: call.Function.Name, Args: args}})
	}
	return parts, nil
}

func answerParts(content string, toolCalls []*genai.Part, forced bool) ([]*genai.Part, error) {
	switch {
	case len(toolCalls) > 0:
		return toolCalls, nil
	case forced:
		return forcedCallParts(content)
	default:
		return []*genai.Part{{Text: content}}, nil
	}
}

func requiresToolCall(config *genai.GenerateContentConfig) bool {
	return config != nil && len(config.Tools) > 0 &&
		config.ToolConfig != nil && config.ToolConfig.FunctionCallingConfig != nil &&
		config.ToolConfig.FunctionCallingConfig.Mode == genai.FunctionCallingConfigModeAny
}

func toolCallFormat(tools []openai.ChatCompletionToolUnionParam) openai.ChatCompletionNewParamsResponseFormatUnion {
	calls := make([]any, 0, len(tools))
	for _, tool := range tools {
		function := tool.GetFunction()
		calls = append(calls, map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":      map[string]any{"const": function.Name},
				"arguments": function.Parameters,
			},
			"required": []string{"name", "arguments"},
		})
	}
	return openai.ChatCompletionNewParamsResponseFormatUnion{OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
		JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{Name: "tool_call", Schema: map[string]any{"anyOf": calls}},
	}}
}

func forcedCallParts(content string) ([]*genai.Part, error) {
	var call struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(content), &call); err != nil || call.Name == "" {
		return nil, fmt.Errorf("llama.cpp answered a required tool call with %q", content[:min(len(content), 200)])
	}
	return []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: newCallID(), Name: call.Name, Args: call.Arguments}}}, nil
}

func newCallID() string {
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	return "call_" + hex.EncodeToString(id)
}

type modelFamily struct {
	matches     func(model string) bool
	thinkingOff func(params *openai.ChatCompletionNewParams) []option.RequestOption
}

var modelFamilies = []modelFamily{
	{
		matches: func(model string) bool { return strings.HasPrefix(model, "gpt-oss") },
		thinkingOff: func(params *openai.ChatCompletionNewParams) []option.RequestOption {
			params.ReasoningEffort = shared.ReasoningEffort(ThinkingLow)
			return nil
		},
	},
}

func thinkingOffFor(model string) func(*openai.ChatCompletionNewParams) []option.RequestOption {
	for _, family := range modelFamilies {
		if family.matches(model) {
			return family.thinkingOff
		}
	}
	return func(*openai.ChatCompletionNewParams) []option.RequestOption {
		return []option.RequestOption{option.WithJSONSet("chat_template_kwargs", map[string]any{"enable_thinking": false})}
	}
}

var plainSpaces = strings.NewReplacer(" ", " ", " ", " ")

func partialResponse(parts []*genai.Part) *adkmodel.LLMResponse {
	return &adkmodel.LLMResponse{
		Content:      &genai.Content{Role: "model", Parts: parts},
		TurnComplete: false,
		Partial:      true,
	}
}

func finalStreamResponse(reasoning string, answer []*genai.Part, usage *genai.GenerateContentResponseUsageMetadata, metadata map[string]any) *adkmodel.LLMResponse {
	return &adkmodel.LLMResponse{
		Content:        &genai.Content{Role: "model", Parts: append(thoughtParts(reasoning), answer...)},
		UsageMetadata:  usage,
		CustomMetadata: metadata,
		TurnComplete:   true,
		Partial:        false,
	}
}

func (l *LlamaCpp) Models(ctx context.Context) ([]string, error) {
	page, err := l.client.Models.List(ctx)
	if err != nil {
		return nil, failed("request", err)
	}
	ids := make([]string, 0, len(page.Data))
	for _, model := range page.Data {
		ids = append(ids, model.ID)
	}
	return ids, nil
}

func (l *LlamaCpp) IsAvailable(ctx context.Context) bool {
	_, err := l.Models(ctx)
	return err == nil
}
