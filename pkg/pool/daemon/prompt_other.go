//go:build !linux && !darwin

package daemon

func readPrompt(string) ([]byte, error) { return nil, errPrompt }
