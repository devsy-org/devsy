package redact

func diagnosticBatchSize(size int, foldedHeaders bool) int {
	if foldedHeaders && size > memberOutKeep {
		return memberOutKeep / 4
	}
	return size
}

// Record rules read the mask as text, so a custom mask could create a credential cue.
func (r *Redactor) streamSafe() *Redactor {
	safe := *r
	safe.mask = defaultMask
	return &safe
}
