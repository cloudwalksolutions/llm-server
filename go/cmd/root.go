package cmd

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer, version string) error {
	return RunContext(context.Background(), args, stdin, stdout, stderr, version)
}

func RunContext(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, version string) error {
	root := &cobra.Command{
		Use:           "cllm [prompt...]",
		Short:         "Talk to your own LLM server",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("cllm version {{.Version}}\n")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usage(err) })
	root.PersistentFlags().String("host", "", "the server, as a hostname or URL (else LLM_HOST, else the config file)")
	root.AddCommand(modelsCmd(), healthCmd(), configCmd())
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	return root.ExecuteContext(ctx)
}
