package cmd

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func settingsFor(c *cobra.Command) (llm.Settings, error) {
	settings, err := llm.LoadSettings()
	if err != nil {
		return llm.Settings{}, err
	}
	if host, _ := c.Flags().GetString("host"); host != "" {
		settings.Host = llm.Setting{Value: host, Source: "flag"}
	}
	if settings.Host.Value == "" {
		return llm.Settings{}, usage(errors.New("no server configured: pass --host, set LLM_HOST, or run `cllm config set host <host>`"))
	}
	return settings, nil
}

func modelFor(c *cobra.Command, model, thinking string) (*llm.LlamaCpp, string, error) {
	settings, err := settingsFor(c)
	if err != nil {
		return nil, "", err
	}
	retries, _ := c.Flags().GetInt("retries")
	timeout, _ := c.Flags().GetDuration("timeout")
	return llm.NewLlamaCpp(llm.LlamaCppConfig{
		BaseURL:    settings.BaseURL(),
		Model:      model,
		APIKey:     settings.Key.Value,
		Thinking:   llm.ThinkingLevel(thinking),
		Timeout:    timeout,
		MaxRetries: &retries,
	}), settings.BaseURL(), nil
}
