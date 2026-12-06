package llm

import "fmt"

type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("llama.cpp returned status %d: %s", e.Status, e.Body)
}
