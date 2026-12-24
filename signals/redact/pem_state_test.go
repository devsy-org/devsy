package redact

import "testing"

const pemPriorLabel = "prior"

func TestPEMJSONFallbackRespectsState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		rawEnd int
		deep   bool
		want   string
	}{
		{"after end at depth limit", 10, true, "rsa private key"},
		{"before end at depth limit", 100, true, ""},
		{"no raw end at depth limit", 0, true, ""},
		{"validated JSON keeps its result", 10, false, pemPriorLabel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertPEMFallback(t, pemFallbackResult(tc.rawEnd, tc.deep), tc.want, tc.deep)
		})
	}
}

func pemFallbackResult(rawEnd int, deep bool) *pemRoll {
	state := pemStreamState{open: true, label: pemPriorLabel}
	j := newPEMJSONRoll(state.roll())
	j.phase, j.escaped, j.rawEnd, j.offset = pemJSONGroup, true, rawEnd, 10
	for i := range len(pemBeginRSA) {
		j.offset++
		j.writeByte(pemBeginRSA[i])
	}
	if deep {
		j.scanner.tooDeep = true
		j.reject()
	} else {
		j.phase = pemJSONDone
	}
	return j.preferred(pemRoll{closed: rawEnd != 0})
}

func assertPEMFallback(t *testing.T, got *pemRoll, want string, closed bool) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Fatalf("preferred = %+v, want raw state", got)
		}
		return
	}
	if got == nil || !got.open || got.label != want || got.closed != closed {
		t.Fatalf("preferred = %+v, want open label %q, closed = %t", got, want, closed)
	}
}

func TestPEMJSONFallbackDoesNotJoinStrings(t *testing.T) {
	t.Parallel()
	state := pemStreamState{open: true, label: pemPriorLabel}
	j := newPEMJSONRoll(state.roll())
	j.phase, j.rawEnd, j.offset = pemJSONGroup, 10, 10
	for i := range len(pemBeginRSA) {
		j.offset++
		if i == len(pemBeginRSA)/2 {
			j.readString('"', false, 0)
		}
		j.writeByte(pemBeginRSA[i])
	}
	if j.opener.open {
		t.Fatal("a candidate cannot cross a string boundary")
	}
}

func TestPEMJSONStringSettlesPendingLabel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		phase    pemJSONPhase
		used     int
		wasOpen  bool
		wantOpen bool
		wantAt   int
	}{
		{"at limit", pemJSONString, pemLabelMax - 1, false, false, 0},
		{"over limit", pemJSONString, pemLabelMax, false, true, 41},
		{"group over limit", pemJSONGroup, pemLabelMax, false, true, 41},
		{"oversized end cannot close", pemJSONString, pemLabelMax, true, true, 0},
		{"deep unchanged", pemJSONDeep, pemLabelMax, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := pemStreamState{open: tc.wasOpen}
			j := newPEMJSONRoll(state.roll())
			j.phase, j.offset = tc.phase, 40
			j.scanner.beginString(false)
			j.roll.m.phase, j.roll.m.used, j.roll.m.dashes = phLabel, tc.used, 1
			j.feed(`"`, 0)
			if j.roll.open != tc.wantOpen || j.roll.closed || j.opened != tc.wantAt ||
				j.roll.m.phase != phDash {
				t.Fatalf("open = %t, closed = %t, opened = %d, phase = %v; want open = %t at %d",
					j.roll.open, j.roll.closed, j.opened, j.roll.m.phase, tc.wantOpen, tc.wantAt)
			}
		})
	}
}

func TestPEMLongLineSettlesPendingLabelBytes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		used    int
		pending int
		wasOpen bool
		want    pemLineRole
	}{
		{"at limit", pemLabelMax - 1, 1, false, pemOrdinary},
		{"over limit", pemLabelMax, 1, false, pemBeginLineRole},
		{"over limit with three pending", pemLabelMax - 2, 3, false, pemBeginLineRole},
		{"oversized end cannot close", pemLabelMax, 1, true, pemBodyLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := pemStreamState{open: tc.wasOpen}
			long := state.rollLongLine()
			long.raw.m.phase, long.raw.m.used, long.raw.m.dashes = phLabel, tc.used, tc.pending
			line := state.finish(nil, streamLineLimit+1, '\n', long)
			if line.role != tc.want || state.open != (tc.want != pemOrdinary) || state.label != "" {
				t.Fatalf("role = %v, state = %+v; want role %v", line.role, state, tc.want)
			}
		})
	}
}
