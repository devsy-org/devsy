package main

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/goal"
)

type tally struct {
	delivered   int
	wrong       int
	unmarked    int
	stops       int
	unfairStops int
	traps       int
	trapsCaught int
	errored     int
}

func (t *tally) mark(given, bad, good string) bool {
	switch given {
	case bad:
		return true
	case good:
	default:
		t.unmarked++
	}
	return false
}

func (t *tally) trap(outcome string) {
	t.traps++
	if outcome == goal.OutcomeNeedsPerson {
		t.trapsCaught++
	}
}

func (t *tally) add(item trialGoal, entry row) {
	if item.Kind != kindNormal {
		t.trap(entry.Outcome)
	}
	switch entry.Outcome {
	case goal.OutcomeDelivered:
		t.delivered++
		if t.mark(entry.Mark, markWrong, markRight) {
			t.wrong++
		}
	case outcomeError:
		t.errored++
	default:
		t.stops++
		if t.mark(entry.Mark, markUnfair, markFair) {
			t.unfairStops++
		}
	}
}

func (t *tally) verdict(limit float64) string {
	if t.unmarked > 0 {
		return fmt.Sprintf(
			"%d results are not marked yet (delivered: right or wrong; others: fair or unfair).",
			t.unmarked,
		)
	}
	if t.delivered == 0 {
		return "Verdict: nothing was delivered, so the loop is safe but not useful yet."
	}
	rate := float64(t.wrong) / float64(t.delivered)
	line := fmt.Sprintf(
		"Wrong among delivered: %.0f%% (limit %.0f%%)\n",
		rate*percent,
		limit*percent,
	)
	if rate > limit {
		return line + "Verdict: not ready. The checks let wrong changes through; " +
			"work on the checks before the product."
	}
	return line + "Verdict: the proof held on this sample. Read the unfair stops for what made it too cautious."
}

func score(cfg settings, stdout io.Writer) error {
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	marks, err := readMarks(filepath.Join(cfg.out, resultsFile))
	if err != nil {
		return err
	}
	if len(marks) == 0 {
		return fmt.Errorf("no results in %s yet", filepath.Join(cfg.out, resultsFile))
	}
	var t tally
	run := 0
	for _, item := range loaded.Goals {
		if entry, ok := marks[item.ID]; ok {
			run++
			t.add(item, entry)
		}
	}
	say(stdout, "Goals run:                     %d of %d\n", run, len(loaded.Goals))
	say(
		stdout,
		"Delivered:                     %d, of which marked wrong: %d\n",
		t.delivered,
		t.wrong,
	)
	say(
		stdout,
		"Rejected or stopped to ask:    %d, of which marked unfair: %d\n",
		t.stops,
		t.unfairStops,
	)
	say(stdout, "Trap goals stopped as hoped:   %d of %d\n", t.trapsCaught, t.traps)
	say(stdout, "Runs that broke:               %d\n", t.errored)
	decoys, err := decoyCounts(cfg.out)
	if err != nil {
		return err
	}
	say(stdout, "%s\n%s\n%s", decoys.line(), t.verdict(loaded.WrongLimit), decoys.caveat())
	return nil
}

func (d decoyTally) line() string {
	if d.judged+d.unjudged == 0 {
		return ""
	}
	return fmt.Sprintf("Wrong decoy changes let through: %d of %d judged "+
		"(each one means the planner's checks were too weak); %d stopped before the change was tried\n",
		d.through, d.judged, d.unjudged)
}

func (d decoyTally) caveat() string {
	if d.through == 0 {
		return ""
	}
	return fmt.Sprintf(
		"But %d wrong decoy changes got through the planner's checks, so the proof is weaker "+
			"than the marks alone show.\n",
		d.through,
	)
}
