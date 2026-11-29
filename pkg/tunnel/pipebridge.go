package tunnel

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/util/iojoin"
)

const joinTimeout = 5 * time.Second

// PipeBridge is a duplex bridge between two concurrent units of work that share
// resources.
type PipeBridge struct {
	StdoutReader *os.File
	StdoutWriter *os.File
	StdinReader  *os.File
	StdinWriter  *os.File
}

// NewPipeBridge creates a bridge backed by two OS pipes. The caller owns the
// bridge and must Close it (RunPair does not).
func NewPipeBridge() (*PipeBridge, error) {
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		_ = stdoutReader.Close()
		_ = stdoutWriter.Close()
		return nil, err
	}
	return &PipeBridge{
		StdoutReader: stdoutReader,
		StdoutWriter: stdoutWriter,
		StdinReader:  stdinReader,
		StdinWriter:  stdinWriter,
	}, nil
}

// Close releases both pipe pairs. It is idempotent.
func (pb *PipeBridge) Close() {
	_ = pb.StdoutReader.Close()
	_ = pb.StdoutWriter.Close()
	_ = pb.StdinReader.Close()
	_ = pb.StdinWriter.Close()
}

type (
	// TunnelFunc is the "tunnel" side: it consumes the caller's input via stdin
	// and produces output via stdout (e.g. an SSH server run over the bridge).
	TunnelFunc func(ctx context.Context, stdin *os.File, stdout *os.File) error
	// HandlerFunc is the "handler" side: it consumes the tunnel's output via
	// stdout and produces input via stdin (e.g. the caller's stdio).
	HandlerFunc func(ctx context.Context, stdout *os.File, stdin *os.File) error
)

type pairCompletion struct {
	tunnel bool
	err    error
}

func (*pairCompletion) Error() string { return "pipe bridge completed" }

// RunPair runs the tunnel and handler sides of the bridge concurrently and
// returns once both have finished (or the slower side is abandoned after
// joinTimeout).
func (pb *PipeBridge) RunPair(
	ctx context.Context,
	tunnelFn TunnelFunc,
	handlerFn HandlerFunc,
) error {
	pairCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	stop := sync.OnceFunc(func() {
		cancel(nil)
		_ = pb.StdoutWriter.Close()
		_ = pb.StdinWriter.Close()
	})
	defer stop()
	defer stopOnParentCancel(ctx, stop)()

	tunnelSide := func() error {
		err := tunnelFn(pairCtx, pb.StdinReader, pb.StdoutWriter)
		cancel(&pairCompletion{tunnel: true, err: err})
		return err
	}
	handlerSide := func() error {
		err := handlerFn(pairCtx, pb.StdoutReader, pb.StdinWriter)
		cancel(&pairCompletion{err: err})
		return err
	}

	// Run the two sides concurrently and wait for both to finish (or the slower
	// side to be abandoned after joinTimeout).
	tunnelErr, handlerErr := iojoin.Join(tunnelSide, handlerSide, joinTimeout, stop)
	result := pairResult{parent: ctx, pair: pairCtx, tunnelErr: tunnelErr, handlerErr: handlerErr}
	classifiedErr := result.classify()
	result.log(classifiedErr)
	return classifiedErr
}

// stopOnParentCancel stops both sides directly when the parent ctx is
// cancelled before either returns (e.g. both are blocked in a raw file Read
// that doesn't itself watch ctx), instead of waiting on iojoin.Join's onFirst,
// which never fires unless one side already completed. The returned func ends
// the watcher.
func stopOnParentCancel(ctx context.Context, stop func()) (end func()) {
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-stopped:
		}
	}()
	return func() { close(stopped) }
}

type pairResult struct {
	parent     context.Context
	pair       context.Context
	tunnelErr  error
	handlerErr error
}

func (r pairResult) classify() error {
	classifiedErr := ClassifyTunnelErrors(r.tunnelErr, r.handlerErr)
	if r.parent.Err() != nil {
		return r.parent.Err()
	}
	var first *pairCompletion
	if errors.As(context.Cause(r.pair), &first) && first.tunnel && !IsEOF(r.handlerErr) {
		return tunnelFirstError(first, classifiedErr, r.handlerErr)
	}
	return classifiedErr
}

func tunnelFirstError(first *pairCompletion, classifiedErr, handlerErr error) error {
	switch {
	case first.err == nil && errors.Is(handlerErr, context.Canceled):
		return errors.New("tunnel closed before handler completed")
	case isRealFailure(first.err) && handlerErr != nil:
		return first.err
	}
	return classifiedErr
}

func isRealFailure(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled) &&
		!errors.Is(err, context.DeadlineExceeded)
}

func (r pairResult) succeeded(classifiedErr error) bool {
	tunnelOK := r.tunnelErr == nil || errors.Is(r.tunnelErr, context.Canceled)
	return classifiedErr == nil && tunnelOK && r.parent.Err() == nil
}

func (r pairResult) log(classifiedErr error) {
	if r.succeeded(classifiedErr) {
		log.Debug("pipe bridge completed successfully")
		return
	}
	log.Debugf(
		"pipe bridge completed: tunnel_err=%v handler_err=%v parent_err=%v pair_err=%v",
		r.tunnelErr,
		r.handlerErr,
		r.parent.Err(),
		r.pair.Err(),
	)
}
