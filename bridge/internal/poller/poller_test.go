package poller

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

type executorFunc func(command string) (string, error)

func (f executorFunc) Execute(command string) (string, error) {
	return f(command)
}

func TestDefaultInterval(t *testing.T) {
	if DefaultInterval != 250*time.Millisecond {
		t.Fatalf("DefaultInterval = %s, want 250ms", DefaultInterval)
	}
}

func TestPollOnceDecodesAndDrains(t *testing.T) {
	calls := 0
	client := executorFunc(func(command string) (string, error) {
		calls++
		if command != PollCommand {
			t.Fatalf("command = %q, want %q", command, PollCommand)
		}
		if calls == 1 {
			return `[{"event":"player.join","player":"alice"}]` + "\n", nil
		}
		return "[]\n", nil
	})
	p := &Poller{Client: client}

	first, err := p.PollOnce()
	if err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	want := []protocol.Event{protocol.PlayerJoin{Player: "alice"}}
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("events = %#v, want %#v", first, want)
	}

	second, err := p.PollOnce()
	if err != nil {
		t.Fatalf("second PollOnce: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("second events = %#v, want none", second)
	}
}

func TestPollOnceErrors(t *testing.T) {
	p := &Poller{Client: executorFunc(func(string) (string, error) {
		return "", errors.New("rcon down")
	})}
	if _, err := p.PollOnce(); err == nil {
		t.Fatal("expected execute error")
	}

	p.Client = executorFunc(func(string) (string, error) { return "not json", nil })
	if _, err := p.PollOnce(); err == nil {
		t.Fatal("expected decode error")
	}

	p.Client = nil
	if _, err := p.PollOnce(); err == nil {
		t.Fatal("expected missing client error")
	}
}

func TestRunPollsOnIntervalAndHandlesEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var calls []time.Time
	client := executorFunc(func(string) (string, error) {
		mu.Lock()
		calls = append(calls, time.Now())
		count := len(calls)
		mu.Unlock()
		if count == 2 {
			cancel()
		}
		return `[{"event":"player.join","player":"alice"}]`, nil
	})

	handled := 0
	p := &Poller{
		Client:   client,
		Interval: 25 * time.Millisecond,
		Handle: func(events []protocol.Event) {
			if len(events) != 1 {
				t.Errorf("handled %d events, want 1", len(events))
			}
			handled++
		},
	}
	if err := p.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("poll calls = %d, want 2", len(calls))
	}
	if gap := calls[1].Sub(calls[0]); gap < 25*time.Millisecond {
		t.Fatalf("gap between polls = %s, want at least 25ms", gap)
	}
	if handled != 2 {
		t.Fatalf("handled batches = %d, want 2", handled)
	}
}

func TestRunUsesDefaultInterval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var first time.Time
	client := executorFunc(func(string) (string, error) {
		if first.IsZero() {
			first = time.Now()
			return "[]", nil
		}
		cancel()
		return "[]", nil
	})
	p := &Poller{Client: client, Interval: 0}
	start := time.Now()
	if err := p.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if elapsed := time.Since(start); elapsed < DefaultInterval {
		t.Fatalf("second poll came after %s, want at least %s", elapsed, DefaultInterval)
	}
}
