package workspacelogs

import "context"

type SetupVerdict struct {
	RunID        string       `json:"runId"`
	CommandState CommandState `json:"commandState"`
	CaptureState CaptureState `json:"captureState"`
	Complete     bool         `json:"complete"`
	Passed       bool         `json:"passed"`
	Failed       []string     `json:"failed"`
	Unresolved   []string     `json:"unresolved"`
}

func (s *Store) Verdict(ctx context.Context, runID string) (*SetupVerdict, error) {
	fold := stateFold{state: map[string]InvocationState{}, latest: map[string]transitionMark{}}
	request := ReadRequest{RunID: runID}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := s.Read(request)
		if err != nil {
			return nil, err
		}
		for i := range page.Records {
			record := &page.Records[i]
			if record.Kind == KindInvocation {
				fold.add(record.ProducerID, record)
			}
		}
		if !page.HasMore {
			return fold.verdict(page), nil
		}
		request.After = page.NextCursor
	}
}

func (f *stateFold) verdict(page *ReadResponse) *SetupVerdict {
	v := &SetupVerdict{
		RunID: page.Run.RunID, CommandState: page.Run.CommandState,
		CaptureState: page.Run.CaptureState, Complete: page.Complete,
		Failed: []string{}, Unresolved: []string{},
	}
	for _, id := range f.order {
		switch f.state[id] {
		case InvocationFailed, InvocationCanceled:
			v.Failed = append(v.Failed, id)
		case InvocationSucceeded, InvocationSkipped:
		default:
			v.Unresolved = append(v.Unresolved, id)
		}
	}
	v.Passed = v.Complete && v.CommandState == CommandSucceeded && len(v.Failed) == 0 &&
		len(v.Unresolved) == 0
	return v
}
