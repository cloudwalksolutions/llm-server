package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func convertSchema(s *genai.Schema) shared.FunctionParameters {
	if s == nil {
		return shared.FunctionParameters{"type": "object", "properties": map[string]any{}}
	}
	schema := shared.FunctionParameters{"type": strings.ToLower(string(s.Type))}
	if schema["type"] == "object" {
		properties := map[string]any{}
		for name, property := range s.Properties {
			properties[name] = map[string]any(convertSchema(property))
		}
		schema["properties"] = properties
	}
	if len(s.Required) > 0 {
		schema["required"] = s.Required
	}
	return schema
}

func ConvertTools(tools []*genai.Tool) []openai.ChatCompletionToolUnionParam {
	var result []openai.ChatCompletionToolUnionParam
	for _, tool := range tools {
		for _, fn := range tool.FunctionDeclarations {
			parameters := convertSchema(fn.Parameters)
			if raw, ok := fn.ParametersJsonSchema.(map[string]any); ok {
				parameters = raw
			}
			function := shared.FunctionDefinitionParam{Name: fn.Name, Parameters: parameters}
			if fn.Description != "" {
				function.Description = openai.String(fn.Description)
			}
			result = append(result, openai.ChatCompletionFunctionTool(function))
		}
	}
	return result
}

func ConvertToChatMessages(contents []*genai.Content) []openai.ChatCompletionMessageParamUnion {
	var messages []openai.ChatCompletionMessageParamUnion
	for _, content := range contents {
		reasoning := thoughts(content)
		for _, part := range content.Parts {
			if part.FunctionCall != nil {
				messages = append(messages, toolCallMessage(part.FunctionCall, reasoning))
				continue
			}
			if part.FunctionResponse != nil {
				messages = append(messages, openai.ToolMessage(marshalArgs(part.FunctionResponse.Response), part.FunctionResponse.ID))
				continue
			}
		}

		text := ExtractText(content)
		if text == "" {
			continue
		}
		shown := pictures(content)
		switch {
		case content.Role == "model":
			messages = append(messages, openai.AssistantMessage(text))
		case len(shown) > 0:
			messages = append(messages, openai.UserMessage(append([]openai.ChatCompletionContentPartUnionParam{openai.TextContentPart(text)}, shown...)))
		default:
			messages = append(messages, openai.UserMessage(text))
		}
	}
	return messages
}

func pictures(content *genai.Content) []openai.ChatCompletionContentPartUnionParam {
	var parts []openai.ChatCompletionContentPartUnionParam
	for _, part := range content.Parts {
		if part.InlineData == nil {
			continue
		}
		url := "data:" + part.InlineData.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(part.InlineData.Data)
		parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: url}))
	}
	return parts
}

func toolCallMessage(call *genai.FunctionCall, reasoning string) openai.ChatCompletionMessageParamUnion {
	assistant := openai.ChatCompletionAssistantMessageParam{
		ToolCalls: []openai.ChatCompletionMessageToolCallUnionParam{{
			OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
				ID: call.ID,
				Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
					Name:      call.Name,
					Arguments: marshalArgs(call.Args),
				},
			},
		}},
	}
	if reasoning != "" {
		assistant.SetExtraFields(map[string]any{"reasoning_content": reasoning})
	}
	return openai.ChatCompletionMessageParamUnion{OfAssistant: &assistant}
}

func withSystemInstruction(messages []openai.ChatCompletionMessageParamUnion, req *adkmodel.LLMRequest) []openai.ChatCompletionMessageParamUnion {
	if req.Config == nil || req.Config.SystemInstruction == nil {
		return messages
	}
	systemText := ExtractText(req.Config.SystemInstruction)
	if systemText == "" {
		return messages
	}
	return append([]openai.ChatCompletionMessageParamUnion{openai.SystemMessage(systemText)}, messages...)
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
