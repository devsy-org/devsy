package pool

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/spf13/cobra"
)

const (
	auditDirFlag     = "dir"
	auditSessionFlag = "session"
	auditSinceFlag   = "since"
	auditUntilFlag   = "until"
)

var (
	errAuditSince   = errors.New("--since must be an RFC3339 timestamp or a YYYY-MM-DD UTC date")
	errAuditUntil   = errors.New("--until must be an RFC3339 timestamp or a YYYY-MM-DD UTC date")
	errAuditWindow  = errors.New("--until must be later than --since")
	errAuditSession = errors.New("--session must not be empty")
)

type auditFlagsSet struct {
	session bool
	since   bool
	until   bool
}

type auditCmd struct {
	dir     string
	session string
	since   string
	until   string
	output  string
}

func NewAuditCmd() *cobra.Command {
	cmd := &auditCmd{}
	command := &cobra.Command{
		Use:   "audit",
		Short: "Read local pool audit records as newline-delimited JSON",
		Long: `Read local pool audit records as newline-delimited JSON.

With --session, --since, or --until, each record must be a valid audit record
and the first invalid one stops the scan. Without a filter, records are printed
as stored and are not checked against the schema.
Warnings go to stderr. Do not merge stderr into stdout.
The directory must be owned by the current user and must not be group or world writable.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.Run(
				cobraCmd.OutOrStdout(),
				cobraCmd.ErrOrStderr(),
				auditFlagsSet{
					session: cobraCmd.Flags().Changed(auditSessionFlag),
					since:   cobraCmd.Flags().Changed(auditSinceFlag),
					until:   cobraCmd.Flags().Changed(auditUntilFlag),
				},
			)
		},
	}
	f := command.Flags()
	f.StringVar(&cmd.dir, auditDirFlag, "", "Path to the local audit directory (required)")
	f.StringVar(&cmd.session, auditSessionFlag, "", "Only include records for this session ID")
	f.StringVar(
		&cmd.since,
		auditSinceFlag,
		"",
		"Include records at or after an RFC3339 time or UTC date",
	)
	f.StringVar(
		&cmd.until,
		auditUntilFlag,
		"",
		"Include records before an RFC3339 time or UTC date",
	)
	f.StringVar(
		&cmd.output,
		names.Output,
		output.ModeJSON,
		"Output format (only json is supported)",
	)
	_ = command.MarkFlagRequired(auditDirFlag)
	return command
}

func (cmd *auditCmd) Run(w, stderr io.Writer, set auditFlagsSet) error {
	if cmd.output != output.ModeJSON {
		return errors.New("pool audit only supports --output json")
	}
	if cmd.dir == "" {
		return errors.New("--dir must not be empty")
	}
	filter, err := cmd.filter(set)
	if err != nil {
		return err
	}
	reader, err := audit.OpenReader(cmd.dir)
	if err != nil {
		return err
	}
	return reader.Scan(
		filter,
		func(line []byte) error {
			return writeAuditRecord(w, line)
		},
		func(warning error) {
			_, _ = fmt.Fprintf(stderr, "warning: %v\n", warning)
		},
	)
}

func (cmd *auditCmd) filter(set auditFlagsSet) (audit.ReaderFilter, error) {
	filter := audit.ReaderFilter{Session: cmd.session}
	if set.session && cmd.session == "" {
		return filter, errAuditSession
	}
	if set.since {
		since, err := parseAuditTime(cmd.since, errAuditSince)
		if err != nil {
			return filter, err
		}
		filter.Since = since
	}
	if set.until {
		until, err := parseAuditTime(cmd.until, errAuditUntil)
		if err != nil {
			return filter, err
		}
		filter.Until = until
	}
	if !validAuditWindow(filter.Since, filter.Until) {
		return filter, errAuditWindow
	}
	return filter, nil
}

func validAuditWindow(since, until *time.Time) bool {
	return since == nil || until == nil || since.Before(*until)
}

func writeAuditRecord(w io.Writer, record []byte) error {
	if _, err := w.Write(record); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

func parseAuditTime(value string, invalid error) (*time.Time, error) {
	if t, err := time.Parse(time.DateOnly, value); err == nil {
		return &t, nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, invalid
	}
	utc := t.UTC()
	return &utc, nil
}
