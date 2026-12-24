// Package analyticsbackend delivers Devsy analytics events to the hosted
// service. It is the only Go package that knows which service that is.
package analyticsbackend

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/posthog/posthog-go"
)

const endpoint = "https://us.i.posthog.com"

type Event struct {
	DistinctID string
	Name       string
	Properties map[string]any
}

type Backend interface {
	Send(Event) error
	Close(context.Context) error
}

type Options struct {
	Key             string
	ShutdownTimeout time.Duration
	Logf            func(message string)
}

func New(opts Options) (Backend, error) {
	return newBackend(endpoint, opts)
}

var vendorText = regexp.MustCompile(`(?i)(https?://)?[a-z0-9.-]*posthog[a-z0-9.-]*(/[^\s"]*)?`)

func scrub(message string) string {
	return vendorText.ReplaceAllString(message, "analytics service")
}

func newBackend(url string, opts Options) (*backend, error) {
	transport, trace := newTracingTransport()
	client, err := posthog.NewWithConfig(opts.Key, posthog.Config{
		Endpoint:        url,
		DisableGeoIP:    new(false),
		Transport:       transport,
		ShutdownTimeout: opts.ShutdownTimeout,
		Logger:          sdkLogger{logf: opts.Logf},
	})
	if err != nil {
		return nil, errors.New(scrub(err.Error()))
	}
	return &backend{client: client, trace: trace}, nil
}

type backend struct {
	client    posthog.Client
	trace     *phaseTrace
	closeOnce sync.Once
}

func (b *backend) Send(event Event) error {
	properties := posthog.NewProperties()
	for k, v := range event.Properties {
		properties.Set(k, v)
	}
	err := b.client.Enqueue(posthog.Capture{
		DistinctId: event.DistinctID,
		Event:      event.Name,
		Properties: properties,
	})
	if err != nil {
		return errors.New(scrub(err.Error()))
	}
	return nil
}

func (b *backend) Close(ctx context.Context) error {
	var err error
	b.closeOnce.Do(func() {
		err = b.client.CloseWithContext(ctx)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w (%s)", context.DeadlineExceeded, scrub(b.trace.summary()))
	default:
		return errors.New(scrub(err.Error()))
	}
}

type sdkLogger struct{ logf func(string) }

func (l sdkLogger) Debugf(format string, args ...any) { l.log(format, args...) }
func (l sdkLogger) Logf(format string, args ...any)   { l.log(format, args...) }
func (l sdkLogger) Warnf(format string, args ...any)  { l.log(format, args...) }
func (l sdkLogger) Errorf(format string, args ...any) { l.log(format, args...) }

func (l sdkLogger) log(format string, args ...any) {
	if l.logf != nil {
		l.logf(scrub(fmt.Sprintf(format, args...)))
	}
}
