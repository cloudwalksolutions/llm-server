package cmd

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func clientFor(c *cobra.Command) (*llm.LlamaCpp, llm.LlamaCppConfig, error) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return nil, cfg, err
	}
	if host, _ := c.Flags().GetString("host"); host != "" {
		cfg.BaseURL = llm.HostURL(host)
	}
	if cfg.BaseURL == "" {
		return nil, cfg, usage(errors.New("no server configured: pass --host, set LLM_HOST, or put host in ~/.config/cllm/config.yaml"))
	}
	retries, _ := c.Flags().GetInt("retries")
	cfg.MaxRetries = &retries
	cfg.Timeout, _ = c.Flags().GetDuration("timeout")
	return llm.NewLlamaCpp(cfg), cfg, nil
}

func truncated(secret string) string {
	if secret == "" {
		return "(none)"
	}
	return secret[:min(3, len(secret))] + "…"
}
