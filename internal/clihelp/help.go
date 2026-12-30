// Package clihelp renders `devsy --help` output.
package clihelp

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/devsy-org/devsy/internal/flags"
	"github.com/spf13/cobra"
	pflag "github.com/spf13/pflag"
	"golang.org/x/term"
)

const (
	indent       = "  "
	descIndent   = "      "
	nameColumn   = 12
	maxNameCol   = 28
	defaultWidth = 80
	maxWidth     = 100
	minWidth     = 40
)

const GroupAnnotation = "devsy.sh/command-group"

// Install applies this renderer to cmd and, since cobra propagates help and
// usage functions to children, every command beneath it.
func Install(cmd *cobra.Command) {
	cmd.SetHelpFunc(func(c *cobra.Command, _ []string) {
		render(c, c.OutOrStdout())
	})
	cmd.SetUsageFunc(func(c *cobra.Command) error {
		render(c, c.ErrOrStderr())
		return nil
	})
}

func render(cmd *cobra.Command, out io.Writer) {
	// colorprofile.NewWriter documents a nil environ as meaning os.Environ(),
	// but v0.4.3 builds an empty map instead, so TERM reads as unset and every
	// profile collapses to NoTTY, silently stripping all color.
	w := colorprofile.NewWriter(out, os.Environ())
	width := wrapWidth(out)

	var b strings.Builder
	writeIntro(&b, cmd, width)
	writeUsage(&b, cmd)
	writeAliases(&b, cmd)
	writeCommands(&b, cmd, width)
	writeFlags(&b, cmd, width)
	writeFooter(&b, cmd)

	_, _ = io.WriteString(w, b.String())
}

func wrapWidth(out io.Writer) int {
	f, ok := out.(interface{ Fd() uintptr })
	if !ok {
		return defaultWidth
	}
	cols, _, err := term.GetSize(int(f.Fd()))
	if err != nil || cols <= 0 {
		return defaultWidth
	}
	return clamp(cols, minWidth, maxWidth)
}

func clamp(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

func writeIntro(b *strings.Builder, cmd *cobra.Command, width int) {
	desc := cmd.Long
	if desc == "" {
		desc = cmd.Short
	}
	if desc == "" {
		return
	}
	b.WriteString(wrapIndent(desc, width, ""))
	b.WriteString("\n\n")
}

func writeUsage(b *strings.Builder, cmd *cobra.Command) {
	section(b, "USAGE")
	if cmd.Runnable() && cmd.Annotations[GroupAnnotation] == "" {
		b.WriteString(indent)
		b.WriteString(cmd.UseLine())
		b.WriteString("\n")
	}
	if cmd.HasAvailableSubCommands() {
		b.WriteString(indent)
		b.WriteString(cmd.CommandPath())
		b.WriteString(" [global-flags] <subcommand>\n")
	}
	if cmd.Example != "" {
		b.WriteString("\n")
		b.WriteString(indentBlock(strings.TrimRight(cmd.Example, "\n"), indent))
		b.WriteString("\n")
	}
	b.WriteString("\n")
}

func writeCommands(b *strings.Builder, cmd *cobra.Command, width int) {
	subs := listedSubcommands(cmd)
	if len(subs) == 0 {
		return
	}

	sort.Slice(subs, func(i, j int) bool { return subs[i].Name() < subs[j].Name() })
	labels, col := commandColumn(subs, width)
	groups := helpGroups[cmd.CommandPath()]
	rows := make([][]commandRow, len(groups)+1)
	for i, sub := range subs {
		index := commandGroupIndex(groups, sub.Name())
		rows[index] = append(
			rows[index],
			commandRow{sub: sub, label: labels[i], col: col, width: width},
		)
	}
	for i, group := range groups {
		writeCommandSection(b, group.title, rows[i])
	}
	remaining := "SUBCOMMANDS"
	if len(groups) != 0 {
		remaining = "OTHER COMMANDS"
	}
	writeCommandSection(b, remaining, rows[len(groups)])
}

func writeCommandSection(b *strings.Builder, title string, rows []commandRow) {
	if len(rows) == 0 {
		return
	}
	section(b, title)
	for _, row := range rows {
		writeCommandRow(b, row)
	}
	b.WriteString("\n")
}

func listedSubcommands(cmd *cobra.Command) []*cobra.Command {
	var subs []*cobra.Command
	for _, sub := range cmd.Commands() {
		if sub.IsAvailableCommand() || sub.IsAdditionalHelpTopicCommand() {
			subs = append(subs, sub)
		}
	}
	return subs
}

// Keep the description column inside the terminal so wrapped text never
// runs past the right edge.
func commandColumn(subs []*cobra.Command, width int) (labels []string, col int) {
	limit := clamp(width/3, nameColumn, maxNameCol)
	labels = make([]string, len(subs))
	col = nameColumn
	for i, sub := range subs {
		labels[i] = commandLabel(sub)
		col = clamp(len(labels[i])+2, col, limit)
	}
	return labels, col
}

type commandRow struct {
	sub   *cobra.Command
	label string
	col   int
	width int
}

func writeCommandRow(b *strings.Builder, row commandRow) {
	b.WriteString(indent)
	b.WriteString(commandStyle.Render(row.sub.Name()))
	if names := aliasNames(row.sub); len(names) > 0 {
		b.WriteString(mutedStyle.Render(" (" + strings.Join(names, ", ") + ")"))
	}
	if row.sub.Short == "" {
		b.WriteString("\n")
		return
	}
	// Pad from the plain label - the styled string carries escape bytes
	// that would otherwise be counted as visible columns.
	if len(row.label) >= row.col {
		// Label overflows the column: start the description on its own line.
		b.WriteString("\n" + strings.Repeat(" ", len(indent)+row.col))
	} else {
		b.WriteString(strings.Repeat(" ", row.col-len(row.label)))
	}
	b.WriteString(wrapHanging(row.sub.Short, row.width, len(indent)+row.col))
	b.WriteString("\n")
}

func aliasNames(cmd *cobra.Command) []string {
	var names []string
	for _, alias := range cmd.Aliases {
		if alias != cmd.Name() {
			names = append(names, alias)
		}
	}
	return names
}

func commandLabel(cmd *cobra.Command) string {
	label := cmd.Name()
	if names := aliasNames(cmd); len(names) > 0 {
		label += " (" + strings.Join(names, ", ") + ")"
	}
	return label
}

func writeAliases(b *strings.Builder, cmd *cobra.Command) {
	names := aliasNames(cmd)
	if len(names) == 0 || !cmd.HasParent() {
		return
	}
	section(b, "ALIASES")
	parent := cmd.Parent().CommandPath()
	for _, name := range names {
		b.WriteString(indent)
		b.WriteString(parent + " " + commandStyle.Render(name))
		b.WriteString("\n")
	}
	b.WriteString("\n")
}

// A command's own persistent flags apply to its subcommands just as inherited
// ones do, so both are listed as global.
func writeFlags(b *strings.Builder, cmd *cobra.Command, width int) {
	persistent := cmd.PersistentFlags()
	var local, global []*pflag.Flag
	cmd.NonInheritedFlags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		if persistent.Lookup(f.Name) != nil {
			global = append(global, f)
			return
		}
		local = append(local, f)
	})
	cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) {
		if !f.Hidden {
			global = append(global, f)
		}
	})

	if len(local) > 0 {
		section(b, "OPTIONS")
		writeFlagList(b, local, width)
	}
	if len(global) > 0 {
		section(b, "GLOBAL OPTIONS")
		b.WriteString(wrapIndent(
			"Global options apply to every subcommand. Each may be set by flag "+
				"or by its environment variable.",
			width, indent,
		))
		b.WriteString("\n\n")
		writeFlagList(b, global, width)
	}
}

func writeFlagList(b *strings.Builder, list []*pflag.Flag, width int) {
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	for _, f := range list {
		b.WriteString(indent)
		b.WriteString(flagSignature(f))
		b.WriteString("\n")
		if usage := flagUsage(f); usage != "" {
			b.WriteString(wrapIndent(usage, width, descIndent))
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
}

func flagSignature(f *pflag.Flag) string {
	var parts []string
	if f.Shorthand != "" {
		parts = append(parts, flagStyle.Render("-"+f.Shorthand))
	}
	name := flagStyle.Render("--" + f.Name)
	if valueType, _ := pflag.UnquoteUsage(f); valueType != "" {
		name += " " + mutedStyle.Render(valueType)
	}
	parts = append(parts, name)

	sig := strings.Join(parts, ", ")
	if env := f.Annotations[flags.EnvAnnotation]; len(env) > 0 {
		sig += mutedStyle.Render(", ") + envVarStyle.Render("$"+env[0])
	}
	if def := defaultText(f); def != "" {
		sig += " " + mutedStyle.Render(def)
	}
	return sig
}

// Zero-ish defaults carry no information, so they are omitted to keep
// signature lines scannable.
func defaultText(f *pflag.Flag) string {
	switch f.DefValue {
	case "", "false", "0", "[]", "0s":
		return ""
	}
	return fmt.Sprintf("(default: %s)", f.DefValue)
}

func flagUsage(f *pflag.Flag) string {
	_, usage := pflag.UnquoteUsage(f)
	return strings.TrimSpace(usage)
}

func writeFooter(b *strings.Builder, cmd *cobra.Command) {
	if !cmd.HasAvailableSubCommands() {
		return
	}
	b.WriteString(mutedStyle.Render(fmt.Sprintf(
		"Run %q for more information about a subcommand.",
		cmd.CommandPath()+" <subcommand> --help",
	)))
	b.WriteString("\n")
}

func section(b *strings.Builder, title string) {
	b.WriteString(headingStyle.Render(title + ":"))
	b.WriteString("\n")
}

func wrapIndent(text string, width int, prefix string) string {
	limit := max(minWidth/2, width-len(prefix))
	wrapped := ansi.Wordwrap(strings.TrimSpace(text), limit, " -")
	return indentBlock(wrapped, prefix)
}

// wrapHanging assumes the first line already begins at column col, so only
// continuation lines are padded to line up under it.
func wrapHanging(text string, width, col int) string {
	limit := max(minWidth/2, width-col)
	lines := strings.Split(ansi.Wordwrap(strings.TrimSpace(text), limit, " -"), "\n")
	pad := strings.Repeat(" ", col)
	for i := 1; i < len(lines); i++ {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n")
}

func indentBlock(text, prefix string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			lines[i] = prefix + line
		}
	}
	return strings.Join(lines, "\n")
}
