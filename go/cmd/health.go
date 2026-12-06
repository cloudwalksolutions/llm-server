package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func healthCmd() *cobra.Command {
	health := &cobra.Command{
		Use:     "health",
		Short:   "Show which server and key are in use, and check that the router answers, the key is accepted, and models are routed",
		Example: "  cllm health",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			client, cfg, err := clientFor(c)
			if err != nil {
				return err
			}
			comfy, _ := llm.DefaultComfyConfig()
			hostFlag, _ := c.Flags().GetString("host")
			from := map[string]string{
				"server":      source(hostFlag != "", "LLM_HOST"),
				"key":         source(false, "LLAMA_API_KEY"),
				"comfyui":     source(false, "COMFYUI_API_HOST"),
				"comfyui_key": source(false, "COMFYUI_MCP_KEY"),
			}
			asJSON, _ := c.Flags().GetBool("json")
			if !asJSON {
				t := newTable(c.OutOrStdout())
				t.row("server", cfg.BaseURL, "from "+from["server"])
				t.row("key", truncated(cfg.APIKey), "from "+from["key"])
				if comfy.Endpoint != "" {
					t.row("comfyui", comfy.Endpoint, "from "+from["comfyui"])
					t.row("comfyui key", truncated(comfy.APIKey), "from "+from["comfyui_key"])
				}
				if err := t.print(); err != nil {
					return err
				}
			}

			if err := routerAnswers(c.Context(), cfg.BaseURL); err != nil {
				return classified(err, cfg.BaseURL)
			}
			models, err := client.Models(c.Context())
			if err != nil {
				return classified(err, cfg.BaseURL)
			}
			if asJSON {
				report := map[string]any{"server": cfg.BaseURL, "key": truncated(cfg.APIKey), "router": "ok", "models": len(models), "from": from}
				if comfy.Endpoint != "" {
					report["comfyui"] = map[string]any{"server": comfy.Endpoint, "key": truncated(comfy.APIKey)}
				}
				return json.NewEncoder(c.OutOrStdout()).Encode(report)
			}
			t := newTable(c.OutOrStdout())
			t.row("router", "ok")
			t.row("key", "accepted")
			t.row("models", strconv.Itoa(len(models)))
			return t.print()
		},
	}
	health.Flags().Bool("json", false, "print the connection and the checks as one JSON object")
	return health
}

func source(flagged bool, env string) string {
	switch {
	case flagged:
		return "--host"
	case os.Getenv(env) != "":
		return "$" + env
	}
	return "~/.config/cllm/config.yaml"
}

func routerAnswers(ctx context.Context, base string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the router answered %d to /health", resp.StatusCode)
	}
	return nil
}
