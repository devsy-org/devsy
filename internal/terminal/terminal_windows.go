package terminal

import "errors"

var errUnsupported = errors.New("named sessions need a Linux workspace")

func Host(string) error { return errUnsupported }

func Attach(string, []string) error { return errUnsupported }
