package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/cloudwalksolutions/llm-server/go/internal/openai"
)

const (
	exitUsage   = 2
	exitNoModel = 3
	exitAuth    = 4
	exitServer  = 5
)

func refusedModel(err error) bool {
	status, ok := errors.AsType[*openai.StatusError](err)
	if !ok || status.Status != http.StatusNotFound {
		return false
	}
	var body struct {
		Error struct {
			Param string `json:"param"`
		} `json:"error"`
	}
	return json.Unmarshal(status.Body, &body) == nil && body.Error.Param == "model"
}

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func usage(err error) error { return &exitError{code: exitUsage, err: err} }

func classified(err error, host string) error {
	if status, ok := errors.AsType[*openai.StatusError](err); ok && status.Status == http.StatusUnauthorized {
		return &exitError{code: exitAuth, err: fmt.Errorf("%s refused the key; set LLAMA_API_KEY or run `cllm config set key <key>`", host)}
	}
	return &exitError{code: exitServer, err: err}
}

func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if exit, ok := errors.AsType[*exitError](err); ok {
		return exit.code
	}
	return 1
}
