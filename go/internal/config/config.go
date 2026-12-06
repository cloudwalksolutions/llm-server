package config

import (
	"errors"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	Host        string `yaml:"host,omitempty"`
	Key         string `yaml:"key,omitempty"`
	ComfyUIHost string `yaml:"comfyui_host,omitempty"`
	ComfyUIKey  string `yaml:"comfyui_key,omitempty"`
}

type File struct {
	Config
	path string
}

func path() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "cllm", "config.yaml"), nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New("$HOME is not set, so there is nowhere to keep the config")
	}
	return filepath.Join(home, ".config", "cllm", "config.yaml"), nil
}

func Open() (*File, error) {
	path, err := path()
	if err != nil {
		return nil, err
	}
	file := &File{path: path}
	text, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return file, nil
	}
	if err != nil {
		return nil, err
	}
	return file, yaml.Unmarshal(text, &file.Config)
}

func (f *File) Save() error {
	_ = os.MkdirAll(filepath.Dir(f.path), 0o700)
	text, _ := yaml.Marshal(f.Config)
	return os.WriteFile(f.path, text, 0o600)
}
