package cmd

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/internal/config"
)

func configCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "config",
		Short: "Remember the server and key in ~/.config/cllm/config.yaml",
	}
	group.AddCommand(&cobra.Command{
		Use:     "set <host|key> <value>",
		Short:   "Save a setting; env vars and flags still win over it",
		Example: "  cllm config set host llm.example.test\n  cllm config set key $LLAMA_API_KEY",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			saved, err := config.Open()
			if err != nil {
				return err
			}
			switch args[0] {
			case "host":
				saved.Host = args[1]
			case "key":
				saved.Key = args[1]
			default:
				return usage(fmt.Errorf("config set takes host or key, not %q", args[0]))
			}
			return saved.Save()
		},
	}, &cobra.Command{
		Use:     "show",
		Short:   "Show the settings in effect and where each comes from",
		Example: "  cllm config show",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			s, err := settingsFor(c)
			if err != nil {
				return err
			}
			show(c.OutOrStdout(), "host", s.host, withScheme)
			show(c.OutOrStdout(), "key", s.key, truncated)
			return nil
		},
	})
	return group
}

func show(out io.Writer, name string, s setting, shown func(string) string) {
	if s.value == "" {
		fmt.Fprintf(out, "%s: (unset)\n", name)
		return
	}
	fmt.Fprintf(out, "%s: %s (%s)\n", name, shown(s.value), s.source)
}

func truncated(secret string) string {
	return secret[:min(4, len(secret))] + "…"
}
