// Package floor reads the factory floor snapshot described in
// docs/floor-snapshot-v1.md.
package floor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	// Version is the only snapshot version this reader accepts.
	Version = 1
	// MaxSize is the largest snapshot accepted, in bytes. An item takes about
	// 150 bytes, so this leaves room for more than 20,000 of them.
	MaxSize = 4 << 20
	// StaleAfter is the age past which a snapshot is stale.
	StaleAfter = 60 * time.Second
)

// Snapshot is one picture of the floor. Fields hold what the file says; see
// the contract for their meaning.
type Snapshot struct {
	Project  string    `json:"project"`
	At       time.Time `json:"at"`
	Stations []Station `json:"stations"`
	Items    []Item    `json:"items"`
	Workers  []Worker  `json:"workers"`
	Flows    []Flow    `json:"flows"`
	Desk     *Desk     `json:"desk"` // nil until the decision desk exists
}

type Station struct {
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	Count       int        `json:"count"`
	Blocked     int        `json:"blocked"`
	OldestSince *time.Time `json:"oldestSince"` // nil when the station is empty
}

type Item struct {
	Key         string    `json:"key"`
	Station     string    `json:"station"`
	Since       time.Time `json:"since"`
	Blocked     bool      `json:"blocked"`
	NeedsPerson bool      `json:"needsPerson"`
	Worker      string    `json:"worker"` // empty when nobody is on it
}

type Worker struct {
	ID      string    `json:"id"`
	Station string    `json:"station"`
	Engine  string    `json:"engine"`
	State   string    `json:"state"`
	Item    string    `json:"item"` // empty when it has no ticket on the floor
	Since   time.Time `json:"since"`
}

type Flow struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Moved24h int    `json:"moved24h"`
}

type Desk struct {
	Waiting      int        `json:"waiting"`
	OldestSince  *time.Time `json:"oldestSince"`
	DecidedToday int        `json:"decidedToday"`
	Budget       int        `json:"budget"`
}

// Load reads and validates the snapshot file at path.
func Load(path string) (*Snapshot, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("floor: %w", err)
	}
	defer file.Close()

	snapshot, err := Decode(file)
	if err != nil {
		return nil, fmt.Errorf("floor: %s: %w", path, err)
	}
	return snapshot, nil
}

// Decode reads and validates one snapshot from r. Unknown fields are ignored.
func Decode(r io.Reader) (*Snapshot, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSize {
		return nil, fmt.Errorf("snapshot is larger than %d bytes", MaxSize)
	}

	// Check the version alone first: another version may have another shape.
	var header struct {
		V *int `json:"v"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if header.V == nil {
		return nil, errors.New("snapshot has no version")
	}
	if *header.V != Version {
		return nil, fmt.Errorf("unknown snapshot version %d, want %d", *header.V, Version)
	}

	var snapshot Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("invalid snapshot: %w", err)
	}
	if err := snapshot.validate(); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

// Stale reports whether the snapshot is older than StaleAfter at now.
func (s *Snapshot) Stale(now time.Time) bool {
	return now.Sub(s.At) > StaleAfter
}

func (s *Snapshot) validate() error {
	if s.At.IsZero() {
		return errors.New(`snapshot has no "at" time`)
	}
	// Without these the floor would draw as empty. An empty items list is fine.
	// The contract promises all six stations but its own example lists one, so
	// only a snapshot with none is refused.
	if len(s.Stations) == 0 {
		return errors.New("snapshot has no stations")
	}
	if s.Items == nil {
		return errors.New("snapshot has no items list")
	}

	for i, station := range s.Stations {
		if err := checkStation(station.ID); err != nil {
			return fmt.Errorf("stations[%d]: %w", i, err)
		}
	}
	for i, item := range s.Items {
		if err := checkStation(item.Station); err != nil {
			return fmt.Errorf("items[%d]: %w", i, err)
		}
	}
	for i, worker := range s.Workers {
		if err := checkStation(worker.Station); err != nil {
			return fmt.Errorf("workers[%d]: %w", i, err)
		}
	}
	for i, flow := range s.Flows {
		if err := checkStation(flow.From); err != nil {
			return fmt.Errorf("flows[%d].from: %w", i, err)
		}
		if err := checkStation(flow.To); err != nil {
			return fmt.Errorf("flows[%d].to: %w", i, err)
		}
	}
	return nil
}

func checkStation(id string) error {
	switch id {
	case "intake", "ready", "build", "review", "ship", "desk":
		return nil
	}
	return fmt.Errorf("unknown station %.40q", id)
}
