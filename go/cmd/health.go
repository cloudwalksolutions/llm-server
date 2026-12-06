package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/spf13/cobra"
)

func healthCmd() *cobra.Command {
	health := &cobra.Command{
		Use:     "health",
		Short:   "Check that the router answers, the key is accepted, and models are routed",
		Example: "  cllm health",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			client, base, err := modelFor(c, "", "")
			if err != nil {
				return err
			}
			if err := routerAnswers(c.Context(), base); err != nil {
				return classified(err, base)
			}
			models, err := client.Models(c.Context())
			if err != nil {
				return classified(err, base)
			}
			if asJSON, _ := c.Flags().GetBool("json"); asJSON {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"router": "ok", "key": "ok", "models": len(models)})
			}
			t := newTable(c.OutOrStdout())
			t.row("router", "ok")
			t.row("key", "ok")
			t.row("models", strconv.Itoa(len(models)))
			return t.print()
		},
	}
	health.Flags().Bool("json", false, "print the checks as one JSON object")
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
