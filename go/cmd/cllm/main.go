package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"golang.org/x/term"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	context.AfterFunc(ctx, stop)
	var stdin io.Reader
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		stdin = os.Stdin
	}
	release := fmt.Sprintf("%s (commit %s, built %s)", version, commit, date)
	err := cmd.RunContext(ctx, os.Args[1:], stdin, os.Stdout, os.Stderr, release)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cllm:", err)
		os.Exit(cmd.ExitCode(err))
	}
}
