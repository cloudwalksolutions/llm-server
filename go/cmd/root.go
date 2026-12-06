package cmd

import (
	"context"
	"io"
	"time"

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
		Args:          cobra.ArbitraryArgs,
		RunE:          func(c *cobra.Command, args []string) error { return prompt(c, args, stdin) },
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("cllm version {{.Version}}\n")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usage(err) })
	root.PersistentFlags().String("host", "", "the server, as a hostname or URL (else LLM_HOST, else host in ~/.config/cllm/config.yaml)")
	root.PersistentFlags().Int("retries", 5, "how many times to retry a request the server fails or refuses to take, as the client package does")
	root.PersistentFlags().Duration("timeout", 10*time.Minute, "how long to wait for one request")
	root.Flags().StringP("model", "m", "", "the model to ask; the server's default when left out (cllm models lists them)")
	root.Flags().StringP("system", "s", "", "a system message to send before the prompt")
	root.Flags().StringArrayP("attach", "a", nil, "an image to show the model (png, jpg, jpeg, webp or gif); repeat for more")
	root.Flags().Bool("no-stream", false, "wait for the whole answer instead of printing it as it comes")
	root.Flags().StringP("reasoning", "r", "", "how hard the model thinks first: off, low, medium or high (off when left out, as the client package does)")
	root.Flags().String("tools", "", "a JSON file of OpenAI tool definitions to offer; prints the calls the model makes and never runs them")
	root.Flags().Bool("json", false, "print one JSON object: content, reasoning, tool_calls, usage, timings")
	root.AddCommand(modelsCmd(), healthCmd(), transcribeCmd(), generateCmd(), videoCmd(), skillsCmd())
	root.SetArgs(append([]string{}, args...))
	root.SetOut(stdout)
	root.SetErr(stderr)
	return root.ExecuteContext(ctx)
}
