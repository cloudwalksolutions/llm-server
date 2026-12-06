package llm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Setting struct {
	Value  string
	Source string
}

type Settings struct {
	Host        Setting
	Key         Setting
	ComfyUIHost Setting
	ComfyUIKey  Setting
}

type Saved struct {
	Host        string `yaml:"host,omitempty"`
	Key         string `yaml:"key,omitempty"`
	ComfyUIHost string `yaml:"comfyui_host,omitempty"`
	ComfyUIKey  string `yaml:"comfyui_key,omitempty"`
}

func LoadSettings() (Settings, error) {
	saved, _, err := readSaved()
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		Host:        resolved(os.Getenv("LLM_HOST"), saved.Host),
		Key:         resolved(os.Getenv("LLAMA_API_KEY"), saved.Key),
		ComfyUIHost: resolved(os.Getenv("COMFYUI_API_HOST"), saved.ComfyUIHost),
		ComfyUIKey:  resolved(os.Getenv("COMFYUI_MCP_KEY"), saved.ComfyUIKey),
	}, nil
}

func SaveSettings(change func(*Saved)) error {
	saved, path, err := readSaved()
	if err != nil {
		return err
	}
	change(&saved)
	text, _ := yaml.Marshal(saved)
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	return os.WriteFile(path, text, 0o600)
}

func (s Settings) BaseURL() string {
	if strings.Contains(s.Host.Value, "://") {
		return strings.TrimRight(s.Host.Value, "/")
	}
	return "https://" + s.Host.Value
}

func resolved(env, file string) Setting {
	switch {
	case env != "":
		return Setting{env, "env"}
	case file != "":
		return Setting{file, "file"}
	}
	return Setting{}
}

func settingsPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "cllm", "config.yaml"), nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New("$HOME is not set, so there is nowhere to keep the config")
	}
	return filepath.Join(home, ".config", "cllm", "config.yaml"), nil
}

func readSaved() (Saved, string, error) {
	path, err := settingsPath()
	if err != nil {
		return Saved{}, "", err
	}
	var saved Saved
	text, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return saved, path, nil
	}
	if err != nil {
		return Saved{}, "", err
	}
	if err := yaml.Unmarshal(text, &saved); err != nil {
		return Saved{}, "", fmt.Errorf("%s: %w", path, err)
	}
	return saved, path, nil
}
