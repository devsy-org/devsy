package batch

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/spf13/cobra"
)

func newStatusCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:     "status [batch-name]",
		Aliases: []string{"list", "ls"},
		Short:   "Summarize all batches or one batch",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return s.listBatches()
			}
			b, err := s.store.Load(args[0])
			if err != nil {
				return err
			}
			return s.printBatch(os.Stdout, b)
		},
	}
}

func (s *session) listBatches() error {
	batches, err := s.store.List()
	if err != nil {
		return err
	}
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		if batches == nil {
			batches = []*batch.Batch{}
		}
		return printJSON(os.Stdout, batches)
	}
	rows := make([][]string, 0, len(batches))
	for _, b := range batches {
		rows = append(rows, []string{
			b.Name, strconv.Itoa(len(b.Repos)), strconv.Itoa(b.Failed()),
			b.Created.Local().Format(time.DateTime),
		})
	}
	_, err = fmt.Fprint(os.Stdout, table.Render(
		[]string{"Name", "Repositories", "Not succeeded", "Created"}, rows))
	return err
}
