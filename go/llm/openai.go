package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type ChatMessage struct {
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type OpenAITool struct {
	Type     string             `json:"type"`
	Function OpenAIToolFunction `json:"function"`
}

type OpenAIToolFunction struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Parameters  *JSONSchema `json:"parameters,omitempty"`
}

type JSONSchema struct {
	Type       string                  `json:"type"`
	Properties *map[string]*JSONSchema `json:"properties,omitempty"`
	Required   []string                `json:"required,omitempty"`
}

func convertSchema(s *genai.Schema) *JSONSchema {
	if s == nil {
		return nil
	}
	js := &JSONSchema{
		Type:     strings.ToLower(string(s.Type)),
		Required: s.Required,
	}
	if js.Type == "object" {
		properties := make(map[string]*JSONSchema)
		for k, v := range s.Properties {
			properties[k] = convertSchema(v)
		}
		js.Properties = &properties
	}
	return js
}

func emptyObjectSchema() *JSONSchema {
	properties := map[string]*JSONSchema{}
	return &JSONSchema{Type: "object", Properties: &properties}
}

func ConvertTools(tools []*genai.Tool) []OpenAITool {
	var result []OpenAITool
	for _, tool := range tools {
		for _, fn := range tool.FunctionDeclarations {
			parameters := convertSchema(fn.Parameters)
			if parameters == nil {
				parameters = emptyObjectSchema()
			}
			result = append(result, OpenAITool{
				Type: "function",
				Function: OpenAIToolFunction{
					Name:        fn.Name,
					Description: fn.Description,
					Parameters:  parameters,
				},
			})
		}
	}
	return result
}

func ConvertToChatMessages(contents []*genai.Content) []ChatMessage {
	var messages []ChatMessage
	for _, content := range contents {
		role := content.Role
		if role == "model" {
			role = "assistant"
		}

		reasoning := thoughts(content)
		for _, part := range content.Parts {
			if part.FunctionCall != nil {
				messages = append(messages, ChatMessage{
					Role:             "assistant",
					ReasoningContent: reasoning,
					ToolCalls: []ToolCall{{
						ID:   part.FunctionCall.ID,
						Type: "function",
						Function: FunctionCall{
							Name:      part.FunctionCall.Name,
							Arguments: marshalArgs(part.FunctionCall.Args),
						},
					}},
				})
				continue
			}

			if part.FunctionResponse != nil {
				messages = append(messages, ChatMessage{
					Role:       "tool",
					ToolCallID: part.FunctionResponse.ID,
					Content:    marshalArgs(part.FunctionResponse.Response),
				})
				continue
			}
		}

		text := ExtractText(content)
		if text != "" {
			messages = append(messages, ChatMessage{
				Role:    role,
				Content: text,
			})
		}
	}
	return messages
}

func withSystemInstruction(messages []ChatMessage, req *adkmodel.LLMRequest) []ChatMessage {
	if req.Config == nil || req.Config.SystemInstruction == nil {
		return messages
	}
	systemText := ExtractText(req.Config.SystemInstruction)
	if systemText == "" {
		return messages
	}
	return append([]ChatMessage{{Role: "system", Content: systemText}}, messages...)
}

func thoughts(content *genai.Content) string {
	var reasoning string
	for _, part := range content.Parts {
		if part.Thought {
			reasoning += part.Text
		}
	}
	return reasoning
}

func marshalArgs(args map[string]any) string {
	if args == nil {
		return "{}"
	}
	b, _ := json.Marshal(args)
	return string(b)
}

func GenerateText(ctx context.Context, model adkmodel.LLM, system, user string) (string, error) {
	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{{Role: "user", Parts: []*genai.Part{{Text: user}}}},
	}
	if system != "" {
		req.Config = &genai.GenerateContentConfig{
			SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: system}}},
		}
	}
	for resp, err := range model.GenerateContent(ctx, req, false) {
		if err != nil {
			return "", fmt.Errorf("LLM call failed: %w", err)
		}
		return strings.TrimSpace(ExtractText(resp.Content)), nil
	}
	return "", nil
}

func ExtractText(content *genai.Content) string {
	if content == nil {
		return ""
	}
	var text string
	for _, part := range content.Parts {
		if part.Text != "" && !part.Thought {
			text += part.Text
		}
	}
	return text
}

func thoughtParts(reasoning string) []*genai.Part {
	if reasoning == "" {
		return nil
	}
	return []*genai.Part{{Text: reasoning, Thought: true}}
}

func usageMetadata(prompt, completion int) *genai.GenerateContentResponseUsageMetadata {
	return &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:     int32(prompt),
		CandidatesTokenCount: int32(completion),
		TotalTokenCount:      int32(prompt + completion),
	}
}
