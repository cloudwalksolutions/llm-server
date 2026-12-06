package cmd

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/internal/openai"
)

func prompt(c *cobra.Command, args []string, stdin io.Reader) error {
	text, err := promptText(args, stdin)
	if err != nil {
		return err
	}
	client, err := clientFor(c)
	if err != nil {
		return err
	}
	model, _ := c.Flags().GetString("model")
	system, _ := c.Flags().GetString("system")
	noStream, _ := c.Flags().GetBool("no-stream")
	reasoning, _ := c.Flags().GetString("reasoning")
	attachments, _ := c.Flags().GetStringArray("attach")
	content, err := attached(text, attachments)
	if err != nil {
		return usage(err)
	}
	req := openai.ChatRequest{
		Model:    model,
		Messages: messages(system, content),
		Stream:   !noStream,
	}
	if err := req.Reasoning(reasoning); err != nil {
		return usage(err)
	}
	toolsFile, _ := c.Flags().GetString("tools")
	if toolsFile != "" {
		tools, err := os.ReadFile(toolsFile)
		if err != nil {
			return usage(err)
		}
		req.Tools = tools
	}
	if req.Stream {
		req.StreamOptions = &openai.StreamOptions{IncludeUsage: true}
	}
	out := c.OutOrStdout()
	asJSON, _ := c.Flags().GetBool("json")
	show := printing(out, c.ErrOrStderr())
	if asJSON || toolsFile != "" {
		show = func(openai.Delta) {}
	}
	result, err := client.Chat(c.Context(), req, show)
	if refusedModel(err) {
		return noSuchModel(c, client, model)
	}
	if err != nil {
		return classified(err, client.BaseURL)
	}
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

func printing(out, errs io.Writer) func(openai.Delta) {
	showReasoning := terminal(errs)
	dim := paletteFor(errs).dim
	reasoned := false
	return func(d openai.Delta) {
		if d.Reasoning != "" && showReasoning {
			fmt.Fprint(errs, dim(d.Reasoning))
			reasoned = true
		}
		if d.Content != "" && reasoned {
			fmt.Fprintln(errs)
			reasoned = false
		}
		fmt.Fprint(out, d.Content)
	}
}

func messages(system string, content any) []openai.Message {
	var all []openai.Message
	if system != "" {
		all = append(all, openai.Message{Role: "system", Content: system})
	}
	return append(all, openai.Message{Role: "user", Content: content})
}

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif"}

func attached(text string, files []string) (any, error) {
	if len(files) == 0 {
		return text, nil
	}
	parts := []map[string]any{{"type": "text", "text": text}}
	for _, file := range files {
		mime, ok := imageTypes[strings.ToLower(filepath.Ext(file))]
		if !ok {
			return nil, fmt.Errorf("%s is not an image the server decodes: attach a png, jpg, jpeg, webp or gif", file)
		}
		picture, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		url := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(picture)
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
	}
	return parts, nil
}

func noSuchModel(c *cobra.Command, client *openai.Client, model string) error {
	routed, err := client.Models(c.Context())
	if err != nil {
		return classified(err, client.BaseURL)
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
