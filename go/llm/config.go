package llm

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

func DefaultConfig() (LlamaCppConfig, error) {
	saved, err := readConfigFile()
	if err != nil {
		return LlamaCppConfig{}, err
	}
	return LlamaCppConfig{
		BaseURL: HostURL(cmp.Or(os.Getenv("LLM_HOST"), saved.Host)),
		APIKey:  cmp.Or(os.Getenv("LLAMA_API_KEY"), saved.Key),
	}, nil
}

func Open() (*LlamaCpp, error) {
	cfg, err := DefaultConfig()
	if err != nil {
		return nil, err
	}
	if cfg.BaseURL == "" {
		return nil, errors.New("no server configured: set LLM_HOST, or host in ~/.config/cllm/config.yaml")
	}
	return NewLlamaCpp(cfg), nil
}

func HostURL(host string) string {
	switch {
	case host == "":
		return ""
	case strings.Contains(host, "://"):
		return strings.TrimRight(host, "/")
	}
	return "https://" + host
}

type configFile struct {
	Host        string `yaml:"host"`
	Key         string `yaml:"key"`
	ComfyUIHost string `yaml:"comfyui_host"`
	ComfyUIKey  string `yaml:"comfyui_key"`
}

func configPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "cllm", "config.yaml"), nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New("$HOME is not set, so there is no config file to read")
	}
	return filepath.Join(home, ".config", "cllm", "config.yaml"), nil
}

func readConfigFile() (configFile, error) {
	path, err := configPath()
	if err != nil {
		return configFile{}, err
	}
	var saved configFile
	text, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return saved, nil
	}
	if err != nil {
		return configFile{}, err
	}
	if err := yaml.Unmarshal(text, &saved); err != nil {
		return configFile{}, fmt.Errorf("%s: %w", path, err)
	}
	return saved, nil
}
