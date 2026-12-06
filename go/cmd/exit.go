package cmd

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/cloudwalksolutions/llm-server/go/internal/openai"
)

const (
	exitUsage  = 2
	exitAuth   = 4
	exitServer = 5
)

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
