package cmd

import (
	"errors"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/internal/config"
	"github.com/cloudwalksolutions/llm-server/go/llm"
)

type setting struct {
	value  string
	source string
}

func resolved(flag, env, file string) setting {
	switch {
	case flag != "":
		return setting{flag, "flag"}
	case env != "":
		return setting{env, "env"}
	case file != "":
		return setting{file, "file"}
	}
	return setting{}
}

type settings struct {
	host setting
	key  setting
}

func settingsFor(c *cobra.Command) (settings, error) {
	saved, err := config.Open()
	if err != nil {
		return settings{}, err
	}
	host, _ := c.Flags().GetString("host")
	return settings{
		host: resolved(host, os.Getenv("LLM_HOST"), saved.Host),
		key:  resolved("", os.Getenv("LLAMA_API_KEY"), saved.Key),
	}, nil
}

func modelFor(c *cobra.Command, model, thinking string) (*llm.LlamaCpp, string, error) {
	s, err := settingsFor(c)
	if err != nil {
		return nil, "", err
	}
	base, err := s.baseURL()
	if err != nil {
		return nil, "", err
	}
	retries, _ := c.Flags().GetInt("retries")
	timeout, _ := c.Flags().GetDuration("timeout")
	return llm.NewLlamaCpp(llm.LlamaCppConfig{
		BaseURL:    base,
		Model:      model,
		APIKey:     s.key.value,
		Thinking:   llm.ThinkingLevel(thinking),
		Timeout:    timeout,
		MaxRetries: &retries,
	}), base, nil
}

func (s settings) baseURL() (string, error) {
	if s.host.value == "" {
		return "", usage(errors.New("no server configured: pass --host, set LLM_HOST, or run `cllm config set host <host>`"))
	}
	return withScheme(s.host.value), nil
}

func withScheme(host string) string {
	if strings.Contains(host, "://") {
		return strings.TrimRight(host, "/")
	}
	return "https://" + host
}
