package cmd

import (
	"encoding/json"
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
			client, err := clientFor(c)
			if err != nil {
				return err
			}
			if err := client.Health(c.Context()); err != nil {
				return classified(err, client.BaseURL)
			}
			models, err := client.Models(c.Context())
			if err != nil {
				return classified(err, client.BaseURL)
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
