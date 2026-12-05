// Package poller drains game events from the mod's /kt-poll command on a
// fixed interval and hands each decoded batch to a callback.
package poller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

const (
	// DefaultInterval is the spec 6.3 pollInterval default.
	DefaultInterval = 250 * time.Millisecond
	// PollCommand is the mod command that drains the outbox.
	PollCommand = "/kt-poll"
)

// Executor is the RCON command surface the poller needs.
type Executor interface {
	Execute(command string) (string, error)
}

// Poller repeatedly calls /kt-poll and decodes the mod's outbox. The zero
// value is not usable; Client must be set.
type Poller struct {
	Client   Executor
	Interval time.Duration
	Handle   func(events []protocol.Event)
}

// PollOnce drains one outbox batch. The mod returns a plain JSON array, with
// an empty batch represented as [].
func (p *Poller) PollOnce() ([]protocol.Event, error) {
	if p == nil || p.Client == nil {
		return nil, errors.New("poller: no RCON client")
	}
	raw, err := p.Client.Execute(PollCommand)
	if err != nil {
		return nil, fmt.Errorf("poller: %s: %w", PollCommand, err)
	}
	events, err := protocol.DecodeEvents(raw)
	if err != nil {
		return nil, fmt.Errorf("poller: decode %s: %w", PollCommand, err)
	}
	return events, nil
}

// Run polls immediately, then once per interval, until ctx ends or a poll
// fails. A non-positive Interval uses DefaultInterval.
func (p *Poller) Run(ctx context.Context) error {
	if p == nil || p.Client == nil {
		return errors.New("poller: no RCON client")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	interval := p.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		events, err := p.PollOnce()
		if err != nil {
			return err
		}
		if len(events) > 0 && p.Handle != nil {
			p.Handle(events)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
