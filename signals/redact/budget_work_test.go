package redact

import "testing"

// These checks count scanner work instead of time, so a quadratic
// regression fails on any machine.

func TestScanWorkStaysBounded(t *testing.T) {
	t.Parallel()
	for name, input := range workShapes(adversarialSize) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, work := scanDocumentsWork(input)
			if limit := scanWorkLimit(len(input)) + len(input); work > limit {
				t.Errorf("read %d bytes of a %d byte input, limit %d", work, len(input), limit)
			}
		})
	}
}

func TestScanWorkGrowsLinearly(t *testing.T) {
	t.Parallel()
	small, large := workShapes(adversarialSize), workShapes(2*adversarialSize)
	for name, input := range small {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, base := scanDocumentsWork(input)
			_, doubled := scanDocumentsWork(large[name])
			if float64(doubled) > 2.5*float64(base)+1024 {
				t.Errorf("work grew from %d to %d bytes when the input doubled", base, doubled)
			}
		})
	}
}

func TestScanWorkOfOrdinaryTextIsOnePass(t *testing.T) {
	t.Parallel()
	inputs := map[string]string{
		"mixed log text": mixedText(),
		"many documents": fillTo("{\"a\":1}", 1<<20),
		"json lines":     repeatLines([]string{mixedLines[8]}),
		"progress lines": repeatLines([]string{"[progress 12%] copying 3 of 25 files"}),
	}
	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			docs, work := scanDocumentsWork(input)
			if work > len(input) {
				t.Errorf("read %d bytes of a %d byte input", work, len(input))
			}
			if len(docs) > 0 && docs[len(docs)-1].kind == docMasked {
				t.Error("ordinary text ended in a masked span")
			}
		})
	}
}
