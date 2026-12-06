package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/genai"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func prompt(c *cobra.Command, args []string, stdin io.Reader) error {
	text, err := promptText(args, stdin)
	if err != nil {
		return err
	}
	model, _ := c.Flags().GetString("model")
	system, _ := c.Flags().GetString("system")
	noStream, _ := c.Flags().GetBool("no-stream")
	reasoning, _ := c.Flags().GetString("reasoning")
	attachments, _ := c.Flags().GetStringArray("attach")
	toolsFile, _ := c.Flags().GetString("tools")
	asJSON, _ := c.Flags().GetBool("json")

	if !slices.Contains([]string{"", "off", "low", "medium", "high"}, reasoning) {
		return usage(fmt.Errorf("reasoning is off, low, medium or high, not %q", reasoning))
	}
	parts, err := attached(text, attachments)
	if err != nil {
		return usage(err)
	}
	tools, err := toolsFrom(toolsFile)
	if err != nil {
		return usage(err)
	}
	client, base, err := modelFor(c, model, reasoning)
	if err != nil {
		return err
	}

	req := &llm.LLMRequest{Contents: []*genai.Content{{Role: "user", Parts: parts}}, Config: &genai.GenerateContentConfig{Tools: tools}}
	if system != "" {
		req.Config.SystemInstruction = &genai.Content{Parts: []*genai.Part{{Text: system}}}
	}

	out := c.OutOrStdout()
	show := printing(out, c.ErrOrStderr())
	if asJSON || toolsFile != "" {
		show = func(*genai.Content) {}
	}
	var final *llm.LLMResponse
	for resp, err := range client.GenerateContent(c.Context(), req, !noStream) {
		if refusedModel(err) {
			return noSuchModel(c, client, model)
		}
		if err != nil {
			return classified(err, base)
		}
		if resp.Partial {
			show(resp.Content)
			continue
		}
		final = resp
	}
	if noStream {
		show(final.Content)
	}

	result := answerOf(final)
	if asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	if toolsFile != "" {
		if result.Content != "" {
			fmt.Fprintln(c.ErrOrStderr(), result.Content)
		}
		return json.NewEncoder(out).Encode(result.ToolCalls)
	}
	if !strings.HasSuffix(result.Content, "\n") {
		fmt.Fprintln(out)
	}
	return nil
}

type answer struct {
	Content   string  `json:"content"`
	Reasoning string  `json:"reasoning"`
	ToolCalls []call  `json:"tool_calls"`
	Usage     *tokens `json:"usage,omitempty"`
	Timings   any     `json:"timings,omitempty"`
}

type call struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type tokens struct {
	Prompt     int32 `json:"prompt_tokens"`
	Completion int32 `json:"completion_tokens"`
	Total      int32 `json:"total_tokens"`
}

func answerOf(final *llm.LLMResponse) answer {
	result := answer{ToolCalls: []call{}, Timings: final.CustomMetadata["timings"]}
	for _, part := range final.Content.Parts {
		switch {
		case part.Thought:
			result.Reasoning += part.Text
		case part.FunctionCall != nil:
			result.ToolCalls = append(result.ToolCalls, call{ID: part.FunctionCall.ID, Name: part.FunctionCall.Name, Arguments: part.FunctionCall.Args})
		default:
			result.Content += part.Text
		}
	}
	if used := final.UsageMetadata; used != nil {
		result.Usage = &tokens{Prompt: used.PromptTokenCount, Completion: used.CandidatesTokenCount, Total: used.TotalTokenCount}
	}
	return result
}

func printing(out, errs io.Writer) func(*genai.Content) {
	showReasoning := terminal(errs)
	dim := paletteFor(errs).dim
	reasoned := false
	return func(content *genai.Content) {
		for _, part := range content.Parts {
			if part.Thought {
				if showReasoning {
					fmt.Fprint(errs, dim(part.Text))
					reasoned = true
				}
				continue
			}
			if part.Text != "" && reasoned {
				fmt.Fprintln(errs)
				reasoned = false
			}
			fmt.Fprint(out, part.Text)
		}
	}
}

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif"}

func attached(text string, files []string) ([]*genai.Part, error) {
	parts := []*genai.Part{{Text: text}}
	for _, file := range files {
		mime, ok := imageTypes[strings.ToLower(filepath.Ext(file))]
		if !ok {
			return nil, fmt.Errorf("%s is not an image the server decodes: attach a png, jpg, jpeg, webp or gif", file)
		}
		picture, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		parts = append(parts, &genai.Part{InlineData: &genai.Blob{MIMEType: mime, Data: picture}})
	}
	return parts, nil
}

func toolsFrom(file string) ([]*genai.Tool, error) {
	if file == "" {
		return nil, nil
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var declared []struct {
		Function struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Parameters  map[string]any `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(text, &declared); err != nil {
		return nil, fmt.Errorf("%s is not a JSON array of OpenAI tools: %w", file, err)
	}
	tool := &genai.Tool{}
	for _, d := range declared {
		tool.FunctionDeclarations = append(tool.FunctionDeclarations, &genai.FunctionDeclaration{
			Name: d.Function.Name, Description: d.Function.Description, ParametersJsonSchema: d.Function.Parameters,
		})
	}
	return []*genai.Tool{tool}, nil
}

func noSuchModel(c *cobra.Command, client *llm.LlamaCpp, model string) error {
	routed, err := client.Models(c.Context())
	if err != nil {
		return classified(err, "")
	}
	return &exitError{code: exitNoModel, err: fmt.Errorf("model not found: %s; the server routes %s", model, strings.Join(routed, ", "))}
}

func promptText(args []string, stdin io.Reader) (string, error) {
	var parts []string
	if stdin != nil {
		piped, err := io.ReadAll(stdin)
		if err != nil {
			return "", err
		}
		if len(piped) > 0 {
			parts = append(parts, string(piped))
		}
	}
	if len(args) > 0 {
		parts = append(parts, strings.Join(args, " "))
	}
	if len(parts) == 0 {
		return "", usage(errors.New("give a prompt as arguments or on stdin"))
	}
	return strings.Join(parts, "\n\n"), nil
}
