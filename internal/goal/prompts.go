package goal

import "strings"

func (l *loop) writerPrompt(env []string) string {
	lines := []string{
		l.task.Goal,
		"",
		"Change only what this goal needs. Other pages and behaviour must stay exactly as they are.",
		"Do not edit these files, they are used to judge the change: " +
			strings.Join(l.contract.Protected, ", ") + ".",
	}
	if l.task.subpath != "" {
		lines = append(lines, "Work only inside "+l.task.subpath+".")
	}
	if len(l.task.Paths) > 0 {
		lines = append(lines, "Stay inside: "+strings.Join(l.task.Paths, ", ")+".")
	}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		switch {
		case value == "":
		case name == "DEVSY_FEEDBACK":
			lines = append(
				lines,
				"",
				"An earlier attempt was rejected by independent checks. Start from the original files and avoid this:",
				value,
			)
		case name == "DEVSY_ANSWER":
			lines = append(lines, "", "Answer to your earlier question: "+value)
		}
	}
	return strings.Join(lines, "\n")
}

func (l *loop) plannerPrompt(planFile string) string {
	return strings.Join([]string{
		"Another agent will change this project to reach the goal below. " +
			"You write the checks that decide whether it did. Do not change any project file.",
		"",
		"Goal: " + l.task.Goal,
		"",
		"The site is built with `" + l.contract.Build + "` into `" + l.contract.Output +
			"` and served from the root of a web address.",
		"Write the file " + planFile + " with this JSON shape:",
		`{"checks": [{"name": "short-name", "run": "shell command"}], "pages": ["/page.html"], "notes": "one sentence"}`,
		"Each check runs later on another machine with DEVSY_URL set to the address of the running site, for example",
		`curl -fsS "$DEVSY_URL/page.html" | grep -q 'text'. Only sh, curl and grep are available there.`,
		"A check sees the built site, not the source files, so look for what the build produces.",
		"A check must exit 0 only when the goal is met, and it must fail on the site as it is now.",
		"pages lists the address paths that should look different once the goal is met; " +
			"every other page must stay the same.",
		`If the goal cannot be checked this way, write {"checks": [], "pages": [], "notes": "why"}.`,
	}, "\n")
}
