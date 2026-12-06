package cmd

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func configCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "config",
		Short: "Remember the server and key in ~/.config/cllm/config.yaml, where the client packages read them too",
	}
	group.AddCommand(&cobra.Command{
		Use:     "set <host|key|comfyui-host|comfyui-key> <value>",
		Short:   "Save a setting; env vars and flags still win over it",
		Example: "  cllm config set host llm.example.test\n  cllm config set key $LLAMA_API_KEY",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			fields := map[string]func(*llm.Saved){
				"host":         func(s *llm.Saved) { s.Host = args[1] },
				"key":          func(s *llm.Saved) { s.Key = args[1] },
				"comfyui-host": func(s *llm.Saved) { s.ComfyUIHost = args[1] },
				"comfyui-key":  func(s *llm.Saved) { s.ComfyUIKey = args[1] },
			}
			change, ok := fields[args[0]]
			if !ok {
				return usage(fmt.Errorf("config set takes host, key, comfyui-host or comfyui-key, not %q", args[0]))
			}
			return llm.SaveSettings(change)
		},
	}, &cobra.Command{
		Use:     "show",
		Short:   "Show the settings in effect and where each comes from",
		Example: "  cllm config show",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			settings, err := llm.LoadSettings()
			if err != nil {
				return err
			}
			if host, _ := c.Flags().GetString("host"); host != "" {
				settings.Host = llm.Setting{Value: host, Source: "flag"}
			}
			out := c.OutOrStdout()
			show(out, "host", settings.Host, func(string) string { return settings.BaseURL() })
			show(out, "key", settings.Key, truncated)
			show(out, "comfyui-host", settings.ComfyUIHost, func(string) string { return settings.ComfyUIHost.Value })
			show(out, "comfyui-key", settings.ComfyUIKey, truncated)
			return nil
		},
	})
	return group
}

func show(out io.Writer, name string, s llm.Setting, shown func(string) string) {
	if s.Value == "" {
		fmt.Fprintf(out, "%s: (unset)\n", name)
		return
	}
	fmt.Fprintf(out, "%s: %s (%s)\n", name, shown(s.Value), s.Source)
}

func truncated(secret string) string {
	return secret[:min(4, len(secret))] + "…"
}
