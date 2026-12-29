package pool

import (
	"encoding/json"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/spf13/cobra"
)

func newSchemaCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema for editing pool.yaml",
		Long: `Print a JSON Schema for this version of pool.yaml to standard output.
Use it for editor completion and structural checks. Run devsy pool validate
for the full checks, including limits that depend on other fields.`,
		Example: "  devsy pool schema > pool.schema.json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			schema, err := poolconfig.EditorSchema()
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(schema)
		},
	}
}
