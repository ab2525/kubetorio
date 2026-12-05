// Package fixture loads the hand-written YAML world files used by the
// render-fixture subcommand. A world is a context, its surface label, and the
// zones, entities and links that make up one static factory.
package fixture

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
	"gopkg.in/yaml.v3"
)

// World is one render-fixture file. Ctx is applied to every op unless the op
// already carries the same value.
type World struct {
	Ctx      string                `yaml:"ctx"`
	Label    string                `yaml:"label"`
	Zones    []protocol.ZoneUpsert `yaml:"zones"`
	Entities []protocol.EntUpsert  `yaml:"entities"`
	Links    []protocol.LinkUpsert `yaml:"links"`
}

// Load reads and validates a YAML world file. Unknown fields are rejected so
// a typo in a hand-written fixture cannot silently disappear.
func Load(path string) (World, error) {
	file, err := os.Open(path)
	if err != nil {
		return World{}, fmt.Errorf("fixture: open %s: %w", path, err)
	}
	defer file.Close()

	world, err := Decode(file)
	if err != nil {
		return World{}, fmt.Errorf("fixture: %s: %w", path, err)
	}
	return world, nil
}

// Decode reads one YAML world from r.
func Decode(r io.Reader) (World, error) {
	var world World
	decoder := yaml.NewDecoder(r)
	decoder.KnownFields(true)
	if err := decoder.Decode(&world); err != nil {
		return World{}, err
	}
	if err := ensureEOF(decoder); err != nil {
		return World{}, err
	}
	if err := world.Normalize(); err != nil {
		return World{}, err
	}
	return world, nil
}

func ensureEOF(decoder *yaml.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple YAML documents are not supported")
		}
		return err
	}
	return nil
}

// Normalize fills defaults, propagates the world context to every op, and
// validates the complete world. It is safe to call more than once.
func (w *World) Normalize() error {
	normalized, err := w.normalized()
	if err != nil {
		return err
	}
	*w = normalized
	return nil
}

func (w World) normalized() (World, error) {
	if strings.TrimSpace(w.Ctx) == "" {
		return World{}, fmt.Errorf("ctx is required")
	}
	if strings.TrimSpace(w.Label) == "" {
		w.Label = w.Ctx
	}

	zones := append([]protocol.ZoneUpsert(nil), w.Zones...)
	entities := append([]protocol.EntUpsert(nil), w.Entities...)
	links := append([]protocol.LinkUpsert(nil), w.Links...)
	w.Zones, w.Entities, w.Links = zones, entities, links

	entityKeys := make(map[string]struct{}, len(entities))
	for i := range entities {
		entity := &entities[i]
		if err := normalizeCtx("entity", entity.Key, w.Ctx, &entity.Ctx); err != nil {
			return World{}, err
		}
		if entity.Key == "" {
			return World{}, fmt.Errorf("entities[%d].key is required", i)
		}
		if entity.Proto == "" {
			return World{}, fmt.Errorf("entity %q proto is required", entity.Key)
		}
		if _, exists := entityKeys[entity.Key]; exists {
			return World{}, fmt.Errorf("duplicate entity key %q", entity.Key)
		}
		entityKeys[entity.Key] = struct{}{}
		if entity.Dir < 0 || entity.Dir > 15 {
			return World{}, fmt.Errorf("entity %q dir must be in 0..15", entity.Key)
		}
		if !finite(entity.Pos.X) || !finite(entity.Pos.Y) {
			return World{}, fmt.Errorf("entity %q pos must be finite", entity.Key)
		}
	}

	zoneIDs := make(map[string]struct{}, len(zones))
	for i := range zones {
		zone := &zones[i]
		if err := normalizeCtx("zone", zone.ID, w.Ctx, &zone.Ctx); err != nil {
			return World{}, err
		}
		if zone.ID == "" {
			return World{}, fmt.Errorf("zones[%d].id is required", i)
		}
		if _, exists := zoneIDs[zone.ID]; exists {
			return World{}, fmt.Errorf("duplicate zone id %q", zone.ID)
		}
		zoneIDs[zone.ID] = struct{}{}
		if zone.Kind == "" {
			zone.Kind = "zone"
		}
		if !finite(zone.Rect.X) || !finite(zone.Rect.Y) ||
			!finite(zone.Rect.W) || !finite(zone.Rect.H) ||
			zone.Rect.W <= 0 || zone.Rect.H <= 0 {
			return World{}, fmt.Errorf("zone %q rect must have finite x/y and positive w/h", zone.ID)
		}
		if !finite(zone.Tint.R) || !finite(zone.Tint.G) ||
			!finite(zone.Tint.B) || !finite(zone.Tint.A) {
			return World{}, fmt.Errorf("zone %q tint must be finite", zone.ID)
		}
	}

	linkIDs := make(map[string]struct{}, len(links))
	for i := range links {
		link := &links[i]
		if err := normalizeCtx("link", link.ID, w.Ctx, &link.Ctx); err != nil {
			return World{}, err
		}
		if link.ID == "" {
			return World{}, fmt.Errorf("links[%d].id is required", i)
		}
		if _, exists := linkIDs[link.ID]; exists {
			return World{}, fmt.Errorf("duplicate link id %q", link.ID)
		}
		linkIDs[link.ID] = struct{}{}
		if _, exists := entityKeys[link.From]; !exists {
			return World{}, fmt.Errorf("link %q source %q is not an entity in the fixture", link.ID, link.From)
		}
		if _, exists := entityKeys[link.To]; !exists {
			return World{}, fmt.Errorf("link %q target %q is not an entity in the fixture", link.ID, link.To)
		}
		if link.Style == "" {
			link.Style = "default"
		}
	}

	return w, nil
}

func normalizeCtx(kind, id, worldCtx string, opCtx *string) error {
	if *opCtx == "" {
		*opCtx = worldCtx
		return nil
	}
	if *opCtx != worldCtx {
		return fmt.Errorf("%s %q ctx %q does not match world ctx %q", kind, id, *opCtx, worldCtx)
	}
	return nil
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

// Ops returns the idempotent op sequence for the world. Zones precede
// entities so their chunks exist, and entities precede links so both link
// endpoints are tracked by the time the line is drawn.
func (w World) Ops() ([]protocol.Op, error) {
	normalized, err := w.normalized()
	if err != nil {
		return nil, err
	}
	w = normalized

	ops := make([]protocol.Op, 0, 1+len(w.Zones)+len(w.Entities)+len(w.Links))
	ops = append(ops, protocol.SurfaceEnsure{Ctx: w.Ctx, Label: w.Label})
	for _, zone := range w.Zones {
		ops = append(ops, zone)
	}
	for _, entity := range w.Entities {
		ops = append(ops, entity)
	}
	for _, link := range w.Links {
		ops = append(ops, link)
	}
	return ops, nil
}

// ExpectedSnapshot is the oracle state a fully applied world should produce.
// It covers the keyed records the fixture describes; surface details and
// render-object ids belong to the mod and are asserted separately.
func (w World) ExpectedSnapshot() (oracle.Snapshot, error) {
	normalized, err := w.normalized()
	if err != nil {
		return oracle.Snapshot{}, err
	}
	w = normalized

	snapshot := oracle.Snapshot{
		Ctx:      w.Ctx,
		Entities: make(map[string]oracle.Entity, len(w.Entities)),
		Zones:    make(map[string]oracle.Zone, len(w.Zones)),
		Links:    make(map[string]oracle.Link, len(w.Links)),
		Alerts:   make(map[string]oracle.Alert),
	}
	for _, zone := range w.Zones {
		tint := oracle.Tint{
			R: zone.Tint.R,
			G: zone.Tint.G,
			B: zone.Tint.B,
			A: zone.Tint.A,
		}
		snapshot.Zones[zone.ID] = oracle.Zone{
			ID:       zone.ID,
			Key:      zone.ID,
			Kind:     zone.Kind,
			Proto:    zone.Kind,
			Rect:     oracle.Rect(zone.Rect),
			Position: oracle.Position{X: zone.Rect.X, Y: zone.Rect.Y},
			Label:    zone.Label,
			Status:   "present",
			Badges:   []string{},
			Gen:      0,
			Flags:    append([]string(nil), zone.Flags...),
			Tint:     &tint,
		}
	}
	for _, entity := range w.Entities {
		snapshot.Entities[entity.Key] = oracle.Entity{
			Key:      entity.Key,
			Proto:    entity.Proto,
			Position: oracle.Position(entity.Pos),
			Status:   entity.Status,
			Badges:   append([]string(nil), entity.Badges...),
			Gen:      0,
			Label:    entity.Label,
			Dir:      entity.Dir,
			Tags:     copyTags(entity.Tags),
		}
	}
	for _, link := range w.Links {
		snapshot.Links[link.ID] = oracle.Link{
			ID:    link.ID,
			Key:   link.ID,
			From:  link.From,
			To:    link.To,
			Style: link.Style,
		}
	}
	return snapshot, nil
}

func copyTags(tags map[string]string) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	copied := make(map[string]string, len(tags))
	for key, value := range tags {
		copied[key] = value
	}
	return copied
}

// ApplyOptions controls one push. Seq defaults to 1 and MaxCommandBytes to
// protocol.DefaultMaxCommandBytes.
type ApplyOptions struct {
	Seq             uint64
	MaxCommandBytes int
}

// Apply pushes the world through /kt-apply in bounded, ordered envelopes. It
// returns the number of envelopes acknowledged before completion or error.
func Apply(ctx context.Context, client *rcon.Client, world World, opts ApplyOptions) (int, error) {
	ops, err := world.Ops()
	if err != nil {
		return 0, err
	}
	seq := opts.Seq
	if seq == 0 {
		seq = 1
	}
	commands, err := rcon.EncodeApplyCommands(seq, ops, opts.MaxCommandBytes)
	if err != nil {
		return 0, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for i, command := range commands {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		raw, err := client.Execute("/kt-apply " + command.Payload)
		if err != nil {
			return i, fmt.Errorf("fixture: /kt-apply seq %d: %w", command.Seq, err)
		}
		reply, err := protocol.ParseApplyReply(raw)
		if err != nil {
			return i, err
		}
		if reply.Seq != command.Seq {
			return i, fmt.Errorf("fixture: /kt-apply reply seq %d, want %d", reply.Seq, command.Seq)
		}
		if !reply.OK() {
			return i, fmt.Errorf("fixture: /kt-apply seq %d: %s", command.Seq, formatApplyErrors(reply.Errors))
		}
		if reply.Applied != len(command.Ops) {
			return i, fmt.Errorf("fixture: /kt-apply seq %d applied %d ops, want %d",
				command.Seq, reply.Applied, len(command.Ops))
		}
	}
	return len(commands), nil
}

func formatApplyErrors(errors []protocol.ApplyError) string {
	parts := make([]string, 0, len(errors))
	for _, applyErr := range errors {
		parts = append(parts, fmt.Sprintf("op %d: %s", applyErr.Op, applyErr.Message))
	}
	return strings.Join(parts, "; ")
}
