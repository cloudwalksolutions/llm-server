package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type Request struct {
	Model    string
	System   string
	Prompt   string
	Images   []Image
	Tools    json.RawMessage
	Thinking ThinkingLevel
}

type Image struct {
	MIME string
	Data []byte
}

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif"}

func ImageFile(path string) (Image, error) {
	mime, ok := imageTypes[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return Image{}, fmt.Errorf("%s is not an image the server decodes: use png, jpg, jpeg, webp or gif", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Image{}, err
	}
	return Image{MIME: mime, Data: data}, nil
}

type Response struct {
	Text         string         `json:"text"`
	Reasoning    string         `json:"reasoning,omitempty"`
	ToolCalls    []ToolCall     `json:"tool_calls,omitempty"`
	FinishReason string         `json:"finish_reason"`
	Usage        Usage          `json:"usage"`
	Timings      map[string]any `json:"timings,omitempty"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type Event interface{ streamed() }

type TextDelta struct{ Text string }

type ReasoningDelta struct{ Text string }

type Done struct{ Response *Response }

func (TextDelta) streamed()      {}
func (ReasoningDelta) streamed() {}
func (Done) streamed()           {}

func Open() (*LlamaCpp, error) {
	settings, err := LoadSettings()
	if err != nil {
		return nil, err
	}
	if settings.Host.Value == "" {
		return nil, errors.New("no server configured: set LLM_HOST or run `cllm config set host <host>`")
	}
	return NewLlamaCpp(LlamaCppConfig{BaseURL: settings.BaseURL(), APIKey: settings.Key.Value}), nil
}

func (l *LlamaCpp) Generate(ctx context.Context, req Request) (*Response, error) {
	adkReq, err := req.asADKRequest()
	if err != nil {
		return nil, err
	}
	var res *Response
	for resp, err := range l.configuredFor(req).GenerateContent(ctx, adkReq, false) {
		if err != nil {
			return nil, err
		}
		res = responseOf(resp)
	}
	return res, nil
}

func (l *LlamaCpp) Stream(ctx context.Context, req Request) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		adkReq, err := req.asADKRequest()
		if err != nil {
			yield(nil, err)
			return
		}
		for resp, err := range l.configuredFor(req).GenerateContent(ctx, adkReq, true) {
			if err != nil {
				yield(nil, err)
				return
			}
			if !resp.Partial {
				yield(Done{Response: responseOf(resp)}, nil)
				return
			}
			for _, part := range resp.Content.Parts {
				var ev Event = TextDelta{Text: part.Text}
				if part.Thought {
					ev = ReasoningDelta{Text: part.Text}
				}
				if !yield(ev, nil) {
					return
				}
			}
		}
	}
}

func (l *LlamaCpp) configuredFor(req Request) *LlamaCpp {
	client := *l
	if req.Model != "" {
		client.modelName = req.Model
	}
	if req.Thinking != "" {
		client.thinking = req.Thinking
	}
	return &client
}

func (r Request) asADKRequest() (*adkmodel.LLMRequest, error) {
	parts := []*genai.Part{{Text: r.Prompt}}
	for _, image := range r.Images {
		parts = append(parts, &genai.Part{InlineData: &genai.Blob{MIMEType: image.MIME, Data: image.Data}})
	}
	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{{Role: "user", Parts: parts}},
		Config:   &genai.GenerateContentConfig{},
	}
	if r.System != "" {
		req.Config.SystemInstruction = &genai.Content{Parts: []*genai.Part{{Text: r.System}}}
	}
	if len(r.Tools) > 0 {
		tools, err := toolsFromJSON(r.Tools)
		if err != nil {
			return nil, err
		}
		req.Config.Tools = tools
	}
	return req, nil
}

func toolsFromJSON(text json.RawMessage) ([]*genai.Tool, error) {
	var declared []struct {
		Function struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Parameters  map[string]any `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(text, &declared); err != nil {
		return nil, fmt.Errorf("tools is not a JSON array of OpenAI tools: %w", err)
	}
	tool := &genai.Tool{}
	for _, d := range declared {
		tool.FunctionDeclarations = append(tool.FunctionDeclarations, &genai.FunctionDeclaration{
			Name: d.Function.Name, Description: d.Function.Description, ParametersJsonSchema: d.Function.Parameters,
		})
	}
	return []*genai.Tool{tool}, nil
}

func responseOf(resp *adkmodel.LLMResponse) *Response {
	res := &Response{FinishReason: string(resp.FinishReason)}
	if timings, ok := resp.CustomMetadata["timings"].(map[string]any); ok {
		res.Timings = timings
	}
	for _, part := range resp.Content.Parts {
		switch {
		case part.Thought:
			res.Reasoning += part.Text
		case part.FunctionCall != nil:
			arguments, _ := json.Marshal(part.FunctionCall.Args)
			res.ToolCalls = append(res.ToolCalls, ToolCall{ID: part.FunctionCall.ID, Name: part.FunctionCall.Name, Arguments: arguments})
		default:
			res.Text += part.Text
		}
	}
	if used := resp.UsageMetadata; used != nil {
		res.Usage = Usage{PromptTokens: int(used.PromptTokenCount), CompletionTokens: int(used.CandidatesTokenCount), TotalTokens: int(used.TotalTokenCount)}
	}
	return res
}
