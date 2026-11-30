package clihelp

import "charm.land/lipgloss/v2"

var accentColor = lipgloss.Color("#7C5CFF")

var (
	headingStyle = lipgloss.NewStyle().Bold(true)
	flagStyle    = lipgloss.NewStyle().Foreground(accentColor).Bold(true)
	envVarStyle  = lipgloss.NewStyle().Foreground(accentColor)
	commandStyle = lipgloss.NewStyle().Bold(true)
	mutedStyle   = lipgloss.NewStyle().Faint(true)
)
