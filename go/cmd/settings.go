package cmd

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/internal/config"
	"github.com/cloudwalksolutions/llm-server/go/internal/openai"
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

func clientFor(c *cobra.Command) (*openai.Client, error) {
	s, err := settingsFor(c)
	if err != nil {
		return nil, err
	}
	base, err := s.baseURL()
	if err != nil {
		return nil, err
	}
	return &openai.Client{BaseURL: base, Key: s.key.value, HTTP: http.DefaultClient}, nil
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
