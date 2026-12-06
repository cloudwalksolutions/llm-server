package cmd

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func clientFor(c *cobra.Command) (*llm.LlamaCpp, string, error) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return nil, "", err
	}
	if host, _ := c.Flags().GetString("host"); host != "" {
		cfg.BaseURL = llm.HostURL(host)
	}
	if cfg.BaseURL == "" {
		return nil, "", usage(errors.New("no server configured: pass --host, set LLM_HOST, or put host in ~/.config/cllm/config.yaml"))
	}
	retries, _ := c.Flags().GetInt("retries")
	cfg.MaxRetries = &retries
	cfg.Timeout, _ = c.Flags().GetDuration("timeout")
	return llm.NewLlamaCpp(cfg), cfg.BaseURL, nil
}
