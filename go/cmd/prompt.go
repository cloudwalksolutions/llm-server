package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func prompt(c *cobra.Command, args []string, stdin io.Reader) error {
	text, err := promptText(args, stdin)
	if err != nil {
		return err
	}
	req, err := requestFrom(c, text)
	if err != nil {
		return err
	}
	client, cfg, err := clientFor(c)
	if err != nil {
		return err
	}
	out, errs := c.OutOrStdout(), c.ErrOrStderr()
	asJSON, _ := c.Flags().GetBool("json")
	noStream, _ := c.Flags().GetBool("no-stream")
	toolsOnly := len(req.Tools) > 0

	var res *llm.Response
	if asJSON || noStream || toolsOnly {
		res, err = client.Generate(c.Context(), req)
	} else {
		res, err = streamed(c, client, req)
	}
	if refusedModel(err) {
		return noSuchModel(c, client, req.Model)
	}
	if err != nil {
		return classified(err, cfg.BaseURL)
	}

	switch {
	case asJSON:
		return json.NewEncoder(out).Encode(res)
	case toolsOnly:
		if res.Text != "" {
			fmt.Fprintln(errs, res.Text)
		}
		return json.NewEncoder(out).Encode(slices.Concat([]llm.ToolCall{}, res.ToolCalls))
	case noStream:
		fmt.Fprint(out, res.Text)
	}
	if !strings.HasSuffix(res.Text, "\n") {
		fmt.Fprintln(out)
	}
	return nil
}

func requestFrom(c *cobra.Command, text string) (llm.Request, error) {
	model, _ := c.Flags().GetString("model")
	system, _ := c.Flags().GetString("system")
	thinking, _ := c.Flags().GetString("reasoning")
	if !slices.Contains([]string{"", "off", "low", "medium", "high"}, thinking) {
		return llm.Request{}, usage(fmt.Errorf("reasoning is off, low, medium or high, not %q", thinking))
	}
	req := llm.Request{Model: model, System: system, Prompt: text, Thinking: llm.ThinkingLevel(thinking)}
	attachments, _ := c.Flags().GetStringArray("attach")
	for _, path := range attachments {
		image, err := llm.ImageFile(path)
		if err != nil {
			return llm.Request{}, usage(err)
		}
		req.Images = append(req.Images, image)
	}
	if toolsFile, _ := c.Flags().GetString("tools"); toolsFile != "" {
		tools, err := os.ReadFile(toolsFile)
		if err != nil {
			return llm.Request{}, usage(err)
		}
		req.Tools = tools
	}
	return req, nil
}

func streamed(c *cobra.Command, client *llm.LlamaCpp, req llm.Request) (*llm.Response, error) {
	out, errs := c.OutOrStdout(), c.ErrOrStderr()
	showReasoning, dim := terminal(errs), paletteFor(errs).dim
	reasoned := false
	for ev, err := range client.Stream(c.Context(), req) {
		if err != nil {
			return nil, err
		}
		switch e := ev.(type) {
		case llm.ReasoningDelta:
			if showReasoning {
				fmt.Fprint(errs, dim(e.Text))
				reasoned = true
			}
		case llm.TextDelta:
			if reasoned {
				fmt.Fprintln(errs)
				reasoned = false
			}
			fmt.Fprint(out, e.Text)
		case llm.Done:
			return e.Response, nil
		}
	}
	return nil, errors.New("the stream ended without an answer")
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
