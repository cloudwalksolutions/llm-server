package cmd

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

const (
	exitUsage   = 2
	exitNoModel = 3
	exitAuth    = 4
	exitServer  = 5
)

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func usage(err error) error { return &exitError{code: exitUsage, err: err} }

func classified(err error, host string) error {
	if errors.Is(err, llm.ErrUnauthorized) {
		return &exitError{code: exitAuth, err: fmt.Errorf("%s refused the key; set LLAMA_API_KEY, or key in ~/.config/cllm/config.yaml", host)}
	}
	return &exitError{code: exitServer, err: err}
}

func refusedModel(err error) bool {
	var body struct {
		Error struct {
			Param string `json:"param"`
		} `json:"error"`
	}
	apiErr, ok := errors.AsType[*llm.Error](err)
	return ok && errors.Is(err, llm.ErrNotFound) && json.Unmarshal([]byte(apiErr.Body), &body) == nil && body.Error.Param == "model"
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
