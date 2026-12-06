package llm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"

	"github.com/cloudwalksolutions/llm-server/go/llm"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type contentGenerator interface {
	GenerateContent(ctx context.Context, req *adkmodel.LLMRequest, stream bool) iter.Seq2[*adkmodel.LLMResponse, error]
}

func userRequest(message string) *adkmodel.LLMRequest {
	return &adkmodel.LLMRequest{
		Contents: []*genai.Content{{Role: "user", Parts: []*genai.Part{{Text: message}}}},
	}
}

func generate(model contentGenerator, message string, stream bool) (string, error) {
	return collectText(model, userRequest(message), stream)
}

func generateWithSystem(model contentGenerator, message, system string, stream bool) (string, error) {
	req := userRequest(message)
	req.Config = &genai.GenerateContentConfig{
		SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: system}}},
	}
	return collectText(model, req, stream)
}

func collectText(model contentGenerator, req *adkmodel.LLMRequest, stream bool) (string, error) {
	var text string
	for resp, err := range model.GenerateContent(context.Background(), req, stream) {
		if err != nil {
			return "", err
		}
		if !resp.Partial {
			text += llm.ExtractText(resp.Content)
		}
	}
	return text, nil
}

func collectResponses(model contentGenerator, req *adkmodel.LLMRequest, stream bool) ([]*adkmodel.LLMResponse, error) {
	var responses []*adkmodel.LLMResponse
	for resp, err := range model.GenerateContent(context.Background(), req, stream) {
		if err != nil {
			return responses, err
		}
		responses = append(responses, resp)
	}
	return responses, nil
}

func collectUsage(model contentGenerator, stream bool) (*genai.GenerateContentResponseUsageMetadata, error) {
	var usage *genai.GenerateContentResponseUsageMetadata
	for resp, err := range model.GenerateContent(context.Background(), userRequest("Hello"), stream) {
		if err != nil {
			return nil, err
		}
		if resp.UsageMetadata != nil {
			usage = resp.UsageMetadata
		}
	}
	return usage, nil
}

func collectFinalNonPartialText(model contentGenerator, stream bool) (string, error) {
	for resp, err := range model.GenerateContent(context.Background(), userRequest("Hello"), stream) {
		if err != nil {
			return "", err
		}
		if resp.Content != nil && !resp.Partial && len(resp.Content.Parts) > 0 {
			return resp.Content.Parts[0].Text, nil
		}
	}
	return "", nil
}

func weatherTool() *genai.Tool {
	return &genai.Tool{FunctionDeclarations: []*genai.FunctionDeclaration{{
		Name:        "get_weather",
		Description: "Gets the weather for a location",
		Parameters: &genai.Schema{
			Type:       genai.TypeObject,
			Properties: map[string]*genai.Schema{"location": {Type: genai.TypeString}},
			Required:   []string{"location"},
		},
	}}}
}

func weatherRequest(message string) *adkmodel.LLMRequest {
	req := userRequest(message)
	req.Config = &genai.GenerateContentConfig{Tools: []*genai.Tool{weatherTool()}}
	return req
}

func requiredWeatherRequest(message string) *adkmodel.LLMRequest {
	req := weatherRequest(message)
	req.Config.ToolConfig = &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{Mode: genai.FunctionCallingConfigModeAny}}
	return req
}

func generateWithFunctionResponse(model contentGenerator, fnName string, result map[string]any) (string, error) {
	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{
			{Role: "user", Parts: []*genai.Part{{Text: "original question"}}},
			{Role: "model", Parts: []*genai.Part{genai.NewPartFromFunctionCall(fnName, nil)}},
			genai.NewContentFromFunctionResponse(fnName, result, "user"),
		},
	}
	return collectText(model, req, false)
}

func collectFunctionCall(model contentGenerator, req *adkmodel.LLMRequest, stream bool) *genai.FunctionCall {
	for resp, err := range model.GenerateContent(context.Background(), req, stream) {
		if err != nil {
			return nil
		}
		if resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part.FunctionCall != nil {
					return part.FunctionCall
				}
			}
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

var serverTimings = map[string]any{"prompt_n": 5, "predicted_n": 3, "predicted_per_second": 40.5}

func writeOpenAIResponse(w http.ResponseWriter, content string) {
	writeJSON(w, map[string]any{
		"choices": []map[string]any{
			{"message": map[string]string{"role": "assistant", "content": content}, "finish_reason": "stop"},
		},
		"usage":   map[string]int{"prompt_tokens": 5, "completion_tokens": 3},
		"timings": serverTimings,
	})
}

func writeOpenAIResponseWithReasoning(w http.ResponseWriter, content, reasoning string) {
	writeJSON(w, map[string]any{
		"choices": []map[string]any{
			{"message": map[string]any{"role": "assistant", "content": content, "reasoning_content": reasoning}, "finish_reason": "stop"},
		},
		"usage": map[string]int{"prompt_tokens": 5, "completion_tokens": 3},
	})
}

func writeOpenAIStreamResponse(w http.ResponseWriter, words ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher := w.(http.Flusher)
	for i, word := range words {
		finish := "null"
		if i == len(words)-1 {
			finish = `"stop"`
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%s\"},\"finish_reason\":%s}]}\n\n", word, finish)
		flusher.Flush()
	}
	timings, _ := json.Marshal(serverTimings)
	_, _ = fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":3,\"total_tokens\":8},\"timings\":%s}\n\n", timings)
	flusher.Flush()
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func writeOpenAIToolCallResponse(w http.ResponseWriter, fnName, argsJSON string) {
	writeJSON(w, map[string]any{
		"choices": []map[string]any{{
			"message": map[string]any{
				"role":    "assistant",
				"content": "",
				"tool_calls": []map[string]any{{
					"id":   "call_123",
					"type": "function",
					"function": map[string]any{
						"name":      fnName,
						"arguments": argsJSON,
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
	})
}

func writeOpenAIStreamToolCallResponse(w http.ResponseWriter, fnName, argsJSON string) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher := w.(http.Flusher)

	writeChunk := func(delta map[string]any, finish any) {
		chunk, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		flusher.Flush()
	}

	mid := len(argsJSON) / 2
	writeChunk(map[string]any{"tool_calls": []map[string]any{{
		"index": 0, "id": "call_123", "type": "function",
		"function": map[string]any{"name": fnName, "arguments": argsJSON[:mid]},
	}}}, nil)
	writeChunk(map[string]any{"tool_calls": []map[string]any{{
		"index":    0,
		"function": map[string]any{"arguments": argsJSON[mid:]},
	}}}, nil)
	writeChunk(map[string]any{}, "tool_calls")

	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func writeOpenAIStreamWithReasoning(w http.ResponseWriter, reasoning, content string) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher := w.(http.Flusher)
	_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"%s\"},\"finish_reason\":null}]}\n\n", reasoning)
	flusher.Flush()
	_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%s\"},\"finish_reason\":\"stop\"}]}\n\n", content)
	flusher.Flush()
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func cutOffMidStream(firstLine string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, firstLine)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
}

func writeOllamaResponse(w http.ResponseWriter, content string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model":   "test-model",
		"message": map[string]string{"role": "assistant", "content": content},
		"done":    true,
	})
}

func writeOllamaResponseWithThinking(w http.ResponseWriter, thinking, content string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model":   "test-model",
		"message": map[string]string{"role": "assistant", "content": content, "thinking": thinking},
		"done":    true,
	})
}

func writeOllamaStreamResponse(w http.ResponseWriter, words ...string) {
	flusher := w.(http.Flusher)
	for i, word := range words {
		done := i == len(words)-1
		chunk := map[string]any{
			"model":   "test-model",
			"message": map[string]string{"role": "assistant", "content": word},
			"done":    done,
		}
		if done {
			chunk["prompt_eval_count"] = 5
			chunk["eval_count"] = 3
		}
		line, _ := json.Marshal(chunk)
		_, _ = w.Write(append(line, '\n'))
		flusher.Flush()
	}
}

func writeOllamaStreamWithThinking(w http.ResponseWriter, thinking, content string) {
	flusher := w.(http.Flusher)
	for _, chunk := range []map[string]any{
		{"model": "test-model", "message": map[string]string{"role": "assistant", "thinking": thinking}, "done": false},
		{"model": "test-model", "message": map[string]string{"role": "assistant", "content": content}, "done": true},
	} {
		line, _ := json.Marshal(chunk)
		_, _ = w.Write(append(line, '\n'))
		flusher.Flush()
	}
}

func writeOllamaStreamToolCallResponse(w http.ResponseWriter, fnName string, args map[string]any) {
	flusher := w.(http.Flusher)
	line, _ := json.Marshal(map[string]any{
		"model": "test-model",
		"message": map[string]any{
			"role": "assistant",
			"tool_calls": []map[string]any{{
				"function": map[string]any{"name": fnName, "arguments": args},
			}},
		},
		"done": true,
	})
	_, _ = w.Write(append(line, '\n'))
	flusher.Flush()
}
