package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type Message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type ChatRequest struct {
	Model           string          `json:"model,omitempty"`
	Messages        []Message       `json:"messages"`
	Stream          bool            `json:"stream"`
	StreamOptions   *StreamOptions  `json:"stream_options,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	TemplateKwargs  map[string]any  `json:"chat_template_kwargs,omitempty"`
	Tools           json.RawMessage `json:"tools,omitempty"`
}

func (r *ChatRequest) Reasoning(level string) error {
	switch level {
	case "":
	case "low", "medium", "high":
		r.ReasoningEffort = level
	case "off":
		if strings.HasPrefix(r.Model, "gpt-oss") {
			r.ReasoningEffort = "low"
		} else {
			r.TemplateKwargs = map[string]any{"enable_thinking": false}
		}
	default:
		return fmt.Errorf("reasoning is off, low, medium or high, not %q", level)
	}
	return nil
}

type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type Delta struct {
	Content   string
	Reasoning string
}

type Result struct {
	Content   string          `json:"content"`
	Reasoning string          `json:"reasoning"`
	ToolCalls []ToolCall      `json:"tool_calls"`
	Usage     json.RawMessage `json:"usage,omitempty"`
	Timings   json.RawMessage `json:"timings,omitempty"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type streamedCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content   string         `json:"content"`
			Reasoning string         `json:"reasoning_content"`
			ToolCalls []streamedCall `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage   json.RawMessage `json:"usage"`
	Timings json.RawMessage `json:"timings"`
}

type calls struct {
	order   []int
	byIndex map[int]*streamedCall
}

func (c *calls) add(fragments []streamedCall) {
	for _, fragment := range fragments {
		call, ok := c.byIndex[fragment.Index]
		if !ok {
			call = &streamedCall{Index: fragment.Index}
			c.byIndex[fragment.Index] = call
			c.order = append(c.order, fragment.Index)
		}
		if fragment.ID != "" {
			call.ID = fragment.ID
		}
		if fragment.Function.Name != "" {
			call.Function.Name = fragment.Function.Name
		}
		call.Function.Arguments += fragment.Function.Arguments
	}
}

func (c *calls) toolCalls() ([]ToolCall, error) {
	made := []ToolCall{}
	for _, index := range c.order {
		call := c.byIndex[index]
		if !json.Valid([]byte(call.Function.Arguments)) {
			return nil, fmt.Errorf("the arguments of the %s call are not JSON: %s", call.Function.Name, call.Function.Arguments)
		}
		made = append(made, ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: json.RawMessage(call.Function.Arguments)})
	}
	return made, nil
}

func (c *Client) Chat(ctx context.Context, req ChatRequest, onDelta func(Delta)) (*Result, error) {
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.send(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if req.Stream {
		return readStream(resp.Body, onDelta)
	}
	return readFull(resp.Body, onDelta)
}

func firstJSON(have, found json.RawMessage) json.RawMessage {
	if len(found) > 0 {
		return found
	}
	return have
}

func readFull(body io.Reader, onDelta func(Delta)) (*Result, error) {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content   string         `json:"content"`
				Reasoning string         `json:"reasoning_content"`
				ToolCalls []streamedCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage   json.RawMessage `json:"usage"`
		Timings json.RawMessage `json:"timings"`
	}
	if err := json.NewDecoder(body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("reading the answer: %w", err)
	}
	result := &Result{Usage: parsed.Usage, Timings: parsed.Timings}
	made := &calls{byIndex: map[int]*streamedCall{}}
	for _, choice := range parsed.Choices {
		for i := range choice.Message.ToolCalls {
			choice.Message.ToolCalls[i].Index = i
		}
		made.add(choice.Message.ToolCalls)
		result.Content += choice.Message.Content
		result.Reasoning += choice.Message.Reasoning
		onDelta(Delta{Content: choice.Message.Content, Reasoning: choice.Message.Reasoning})
	}
	var err error
	result.ToolCalls, err = made.toolCalls()
	return result, err
}

func readStream(body io.Reader, onDelta func(Delta)) (*Result, error) {
	result := &Result{}
	made := &calls{byIndex: map[int]*streamedCall{}}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			var err error
			result.ToolCalls, err = made.toolCalls()
			return result, err
		}
		var parsed chunk
		if err := json.Unmarshal([]byte(data), &parsed); err != nil {
			continue
		}
		result.Usage = firstJSON(result.Usage, parsed.Usage)
		result.Timings = firstJSON(result.Timings, parsed.Timings)
		for _, choice := range parsed.Choices {
			made.add(choice.Delta.ToolCalls)
			if choice.Delta.Content != "" || choice.Delta.Reasoning != "" {
				result.Content += choice.Delta.Content
				result.Reasoning += choice.Delta.Reasoning
				onDelta(Delta{Content: choice.Delta.Content, Reasoning: choice.Delta.Reasoning})
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("the stream was cut: %w", err)
	}
	return nil, errors.New("the stream ended before the answer was complete")
}
