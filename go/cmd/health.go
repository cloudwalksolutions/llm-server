package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
			if err := routerAnswers(c.Context(), cfg.BaseURL); err != nil {
				return classified(err, cfg.BaseURL)
			}
			models, err := client.Models(c.Context())
			if err != nil {
				return classified(err, cfg.BaseURL)
			}
			comfy, _ := llm.DefaultComfyConfig()
			if asJSON, _ := c.Flags().GetBool("json"); asJSON {
				report := map[string]any{"server": cfg.BaseURL, "key": truncated(cfg.APIKey), "router": "ok", "models": len(models)}
				if comfy.Endpoint != "" {
					report["comfyui"] = map[string]any{"server": comfy.Endpoint, "key": truncated(comfy.APIKey)}
				}
				return json.NewEncoder(c.OutOrStdout()).Encode(report)
			}
			t := newTable(c.OutOrStdout())
			t.row("server", cfg.BaseURL)
			t.row("key", truncated(cfg.APIKey)+" (accepted)")
			t.row("router", "ok")
			t.row("models", strconv.Itoa(len(models)))
			if comfy.Endpoint != "" {
				t.row("comfyui", comfy.Endpoint+" (key "+truncated(comfy.APIKey)+")")
			}
			return t.print()
		},
	}
	health.Flags().Bool("json", false, "print the connection and the checks as one JSON object")
	return health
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
