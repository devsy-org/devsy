package analytics

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/internal/analyticsbackend"
	"github.com/devsy-org/devsy/pkg/log"
)

const flushTimeout = 2 * time.Second

var apiKey = ""

var Dry = false

const logPrefix = "Devsy analytics: "

func NewClient() Client {
	if apiKey == "" {
		log.Debug(logPrefix + "off, this build is not configured to send")
		return NewNoopClient()
	}

	backend, err := analyticsbackend.New(analyticsbackend.Options{
		Key:             apiKey,
		ShutdownTimeout: flushTimeout,
		Logf:            logBackend,
	})
	if err != nil {
		log.Debugf(logPrefix+"failed to start: %v", err)
		return NewNoopClient()
	}

	return &client{backend: backend, flushTimeout: flushTimeout}
}

func logBackend(message string) {
	log.Debug(logPrefix + message)
}

type client struct {
	backend      analyticsbackend.Backend
	flushTimeout time.Duration
}

func (c *client) RecordEvent(event Event) {
	eventData, ok := event["event"]
	if !ok {
		return
	}

	machineID, _ := eventData[KeyMachineID].(string)
	eventType, _ := eventData[KeyType].(string)
	properties := buildProperties(event)

	if Dry {
		log.Infof(
			logPrefix+"event type=%s machine_id=%s properties=%v",
			eventType, machineID, properties,
		)
		return
	}

	if machineID == "" {
		log.Debugf(logPrefix+"skipping event with empty machine_id: %s", eventType)
		return
	}

	if err := c.backend.Send(analyticsbackend.Event{
		DistinctID: machineID,
		Name:       eventType,
		Properties: properties,
	}); err != nil {
		log.Debugf(logPrefix+"error recording event: %v", err)
	}
}

func isReservedKey(k string) bool {
	return k == KeyType || k == KeyMachineID || k == KeyTimestamp
}

func buildProperties(event Event) map[string]any {
	properties := map[string]any{}

	for _, group := range []string{"event", "user"} {
		for k, v := range event[group] {
			if !isReservedKey(k) {
				properties[k] = v
			}
		}
	}

	return properties
}

func (c *client) Flush() {
	if Dry {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.flushTimeout)
	defer cancel()
	switch err := c.backend.Close(ctx); {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded):
		log.Debugf(
			logPrefix+"flush timed out after %s; dropping queued events: %v",
			c.flushTimeout, err,
		)
	default:
		log.Debugf(logPrefix+"error flushing: %v", err)
	}
}
