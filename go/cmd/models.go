package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

func modelsCmd() *cobra.Command {
	models := &cobra.Command{
		Use:     "models",
		Short:   "List the models the server routes to",
		Example: "  cllm models",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			client, base, err := modelFor(c, "", "")
			if err != nil {
				return err
			}
			models, err := client.Models(c.Context())
			if err != nil {
				return classified(err, base)
			}
			if asJSON, _ := c.Flags().GetBool("json"); asJSON {
				return json.NewEncoder(c.OutOrStdout()).Encode(models)
			}
			for _, model := range models {
				fmt.Fprintln(c.OutOrStdout(), model)
			}
			return nil
		},
	}
	models.Flags().Bool("json", false, "print the model ids as a JSON array")
	return models
}
