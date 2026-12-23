// Package oracle defines and parses the /kt-dump test oracle. A Snapshot is
// the complete keyed view of one kube context assembled from all pages.
package oracle

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Position is a map position in tiles.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Rect is an axis-aligned rectangle in tiles.
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Tint is an RGBA colour in Factorio's 0..1 component range.
type Tint struct {
	R float64 `json:"r"`
	G float64 `json:"g"`
	B float64 `json:"b"`
	A float64 `json:"a"`
}

// Entity is one tracked world entity in the oracle.
type Entity struct {
	Key        string            `json:"key"`
	Proto      string            `json:"proto"`
	Position   Position          `json:"position"`
	Status     string            `json:"status"`
	Badges     []string          `json:"badges"`
	Gen        uint64            `json:"gen,omitempty"`
	Label      string            `json:"label,omitempty"`
	Dir        int               `json:"dir,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Tint       *Tint             `json:"tint,omitempty"`
	Appearance *Appearance       `json:"appearance,omitempty"`
	Items      []string          `json:"items,omitempty"`
}

// Appearance is the mod's visual treatment of an entity, as exposed by
// /kt-dump so headless tests can assert what a player would see.
type Appearance struct {
	Mode             string              `json:"mode"`
	Working          bool                `json:"working"`
	Ghost            bool                `json:"ghost"`
	Tinted           bool                `json:"tinted"`
	Tint             *Tint               `json:"tint,omitempty"`
	Deconstructing   bool                `json:"deconstructing"`
	Fire             bool                `json:"fire"`
	Explosion        bool                `json:"explosion"`
	Explosions       int                 `json:"explosions"`
	RestartCount     int                 `json:"restart_count"`
	BadgeSprites     []string            `json:"badge_sprites"`
	NativeStatus     int                 `json:"native_status"`
	DisabledByScript bool                `json:"disabled_by_script"`
	RenderIDs        AppearanceRenderIDs `json:"render_ids"`
}

// AppearanceRenderIDs proves the visual objects exist without making their
// process-local ids part of oracle equality.
type AppearanceRenderIDs struct {
	Badges  []uint64 `json:"badges"`
	Tint    uint64   `json:"tint"`
	Dark    uint64   `json:"dark"`
	Restart uint64   `json:"restart"`
	Ghost   bool     `json:"ghost"`
	Fire    bool     `json:"fire"`
}

// Link is one rendered line between two entity keys.
type Link struct {
	ID           string    `json:"id"`
	Key          string    `json:"key"`
	From         string    `json:"from"`
	To           string    `json:"to"`
	Style        string    `json:"style"`
	RenderID     uint64    `json:"render_id"`
	Valid        bool      `json:"valid"`
	FromPosition *Position `json:"from_position"`
	ToPosition   *Position `json:"to_position"`
}

// Alert is one map alert attached to an entity.
type Alert struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Severity    string    `json:"severity"`
	Text        string    `json:"text"`
	TTL         int       `json:"ttl"`
	CreatedTick uint64    `json:"created_tick"`
	ExpiresTick uint64    `json:"expires_tick"`
	Position    *Position `json:"position"`
}

// ContextState is the ctx.state display state held by the mod.
type ContextState struct {
	Ctx           string `json:"ctx"`
	Connected     bool   `json:"connected"`
	ServerVersion string `json:"server_version"`
	Mode          string `json:"mode"`
	Frozen        bool   `json:"frozen"`
}

// Plaza is the context's origin display text.
type Plaza struct {
	Text     string `json:"text"`
	RenderID uint64 `json:"render_id"`
	Valid    bool   `json:"valid"`
	Visible  bool   `json:"visible"`
}

// ChunkStatus reports generation and chart coverage for an area.
type ChunkStatus struct {
	Total           int  `json:"total"`
	Generated       int  `json:"generated"`
	Charted         int  `json:"charted"`
	Prepared        bool `json:"prepared"`
	ChartRequested  bool `json:"chart_requested"`
	GenerationCalls int  `json:"generation_calls"`
	ChartCalls      int  `json:"chart_calls"`
}

// TileCounts summarises the district tiles currently painted on a surface.
type TileCounts struct {
	Lab         int `json:"lab"`
	District    int `json:"district"`
	Plot        int `json:"plot"`
	Border      int `json:"border"`
	BorderLeft  int `json:"border_left"`
	BorderRight int `json:"border_right"`
}

// Surface is the context surface and its plaza, as exposed by /kt-dump.
type Surface struct {
	Ctx              string        `json:"ctx"`
	Name             string        `json:"name"`
	Surface          string        `json:"surface"`
	Label            string        `json:"label"`
	Exists           bool          `json:"exists"`
	LabTiles         bool          `json:"lab_tiles"`
	AlwaysDay        bool          `json:"always_day"`
	Darkness         float64       `json:"darkness"`
	PeacefulMode     bool          `json:"peaceful_mode"`
	NoEnemiesMode    bool          `json:"no_enemies_mode"`
	EnemyCount       int           `json:"enemy_count"`
	NoEnemies        bool          `json:"no_enemies"`
	GenerationCalls  int           `json:"generation_calls"`
	ChartCalls       int           `json:"chart_calls"`
	ChartRequested   bool          `json:"chart_requested"`
	WorldInitialized bool          `json:"world_initialized"`
	GeneratedChunks  int           `json:"generated_chunks"`
	ChunksGenerated  int           `json:"chunks_generated"`
	ChunksCharted    int           `json:"chunks_charted"`
	ChunksTotal      int           `json:"chunks_total"`
	PlazaChunks      ChunkStatus   `json:"plaza_chunks"`
	Chunks           ChunkStatus   `json:"chunks"`
	TileCounts       TileCounts    `json:"tile_counts"`
	ChartTags        int           `json:"chart_tags"`
	State            *ContextState `json:"state"`
	Plaza            *Plaza        `json:"plaza"`
}

// ZoneTiles reports the tile names painted inside a zone.
type ZoneTiles struct {
	Painted    bool   `json:"painted"`
	PaintCalls int    `json:"paint_calls"`
	Plot       string `json:"plot"`
	Border     string `json:"border"`
	Corner     string `json:"corner"`
	Inside     string `json:"inside"`
	Center     string `json:"center"`
}

// Nameplate is a zone's world text object.
type Nameplate struct {
	Text     string    `json:"text"`
	RenderID uint64    `json:"render_id"`
	Valid    bool      `json:"valid"`
	Target   *Position `json:"target"`
}

// ZoneCaption is a zone's large text object. Text is what is drawn, after any
// shortening.
type ZoneCaption struct {
	Text     string    `json:"text"`
	Size     float64   `json:"size"`
	RenderID uint64    `json:"render_id"`
	Valid    bool      `json:"valid"`
	Target   *Position `json:"target"`
}

// MapTag is a zone's chart tag.
type MapTag struct {
	Text      string    `json:"text"`
	TagNumber int       `json:"tag_number"`
	Valid     bool      `json:"valid"`
	Position  *Position `json:"position"`
}

// ZoneRenderIDs holds the render/tag identifiers a zone owns.
type ZoneRenderIDs struct {
	Nameplate uint64 `json:"nameplate"`
	MapTag    int    `json:"map_tag"`
}

// Zone is one tracked zone in the oracle. Key and ID are the same stable
// zone identifier; Key makes the common entity/zone record shape explicit.
type Zone struct {
	ID        string         `json:"id"`
	Key       string         `json:"key"`
	Kind      string         `json:"kind"`
	Proto     string         `json:"proto"`
	Rect      Rect           `json:"rect"`
	Position  Position       `json:"position"`
	Label     string         `json:"label"`
	Status    string         `json:"status"`
	Badges    []string       `json:"badges"`
	Gen       uint64         `json:"gen,omitempty"`
	Flags     []string       `json:"flags,omitempty"`
	Tint      *Tint          `json:"tint,omitempty"`
	Surface   string         `json:"surface,omitempty"`
	Tiles     *ZoneTiles     `json:"tiles,omitempty"`
	Nameplate *Nameplate     `json:"nameplate,omitempty"`
	Caption   *ZoneCaption   `json:"caption,omitempty"`
	MapTag    *MapTag        `json:"map_tag,omitempty"`
	RenderIDs *ZoneRenderIDs `json:"render_ids,omitempty"`
	Chunks    *ChunkStatus   `json:"chunks,omitempty"`
}

// StorageSummary reports the spec 7.2 storage collections without making
// every page carry the full (potentially large) by_unit and outbox tables.
type StorageSummary struct {
	ProtocolVersion int  `json:"protocol_version"`
	Entities        int  `json:"entities"`
	ByUnit          int  `json:"by_unit"`
	Zones           int  `json:"zones"`
	Links           int  `json:"links"`
	Alerts          int  `json:"alerts"`
	Pending         int  `json:"pending"`
	Outbox          int  `json:"outbox"`
	Surfaces        int  `json:"surfaces"`
	Frozen          bool `json:"frozen"`
}

// Dump is one page returned by /kt-dump.
type Dump struct {
	Ctx        string         `json:"ctx"`
	Generation uint64         `json:"generation"`
	Frozen     bool           `json:"frozen"`
	Surface    *Surface       `json:"surface"`
	CtxState   *ContextState  `json:"ctx_state"`
	Entities   []Entity       `json:"entities"`
	Zones      []Zone         `json:"zones"`
	Links      []Link         `json:"links"`
	Alerts     []Alert        `json:"alerts"`
	Storage    StorageSummary `json:"storage"`
	Cursor     int            `json:"cursor"`
	NextCursor *int           `json:"next_cursor"`
	Total      int            `json:"total"`
	Done       bool           `json:"done"`
	Error      string         `json:"error,omitempty"`
}

// Snapshot is the complete state of one context, keyed by stable IDs.
type Snapshot struct {
	Ctx        string
	Generation uint64
	Frozen     bool
	Surface    *Surface
	CtxState   *ContextState
	Entities   map[string]Entity
	Zones      map[string]Zone
	Links      map[string]Link
	Alerts     map[string]Alert
	Storage    StorageSummary
}

// Parse decodes one /kt-dump response. rcon.print's trailing newline is
// intentionally tolerated.
func Parse(payload string) (Dump, error) {
	var dump Dump
	if err := json.Unmarshal([]byte(strings.TrimSpace(payload)), &dump); err != nil {
		return Dump{}, fmt.Errorf("decode /kt-dump response: %w", err)
	}
	if dump.Error != "" {
		return Dump{}, fmt.Errorf("/kt-dump: %s", dump.Error)
	}
	if dump.Ctx == "" {
		return Dump{}, fmt.Errorf("decode /kt-dump response: missing ctx")
	}
	return dump, nil
}

// Merge combines the complete ordered set of pages into a Snapshot. It
// verifies cursor continuity, a consistent generation and unique keys.
func Merge(pages []Dump) (Snapshot, error) {
	if len(pages) == 0 {
		return Snapshot{}, fmt.Errorf("oracle: no pages")
	}

	first := pages[0]
	snapshot := Snapshot{
		Ctx:        first.Ctx,
		Generation: first.Generation,
		Frozen:     first.Frozen,
		Surface:    first.Surface,
		CtxState:   first.CtxState,
		Entities:   make(map[string]Entity),
		Zones:      make(map[string]Zone),
		Links:      make(map[string]Link),
		Alerts:     make(map[string]Alert),
		Storage:    first.Storage,
	}
	expectedCursor := 0
	covered := 0

	for index, page := range pages {
		if page.Ctx != snapshot.Ctx {
			return Snapshot{}, fmt.Errorf("oracle: page %d ctx = %q, want %q", index, page.Ctx, snapshot.Ctx)
		}
		if page.Generation != snapshot.Generation {
			return Snapshot{}, fmt.Errorf("oracle: page %d generation = %d, want %d", index, page.Generation, snapshot.Generation)
		}
		if page.Frozen != snapshot.Frozen {
			return Snapshot{}, fmt.Errorf("oracle: page %d frozen = %t, want %t", index, page.Frozen, snapshot.Frozen)
		}
		if page.Total != first.Total {
			return Snapshot{}, fmt.Errorf("oracle: page %d total = %d, want %d", index, page.Total, first.Total)
		}
		if page.Cursor != expectedCursor {
			return Snapshot{}, fmt.Errorf("oracle: page %d cursor = %d, want %d", index, page.Cursor, expectedCursor)
		}

		for _, entity := range page.Entities {
			if _, exists := snapshot.Entities[entity.Key]; exists {
				return Snapshot{}, fmt.Errorf("oracle: duplicate entity key %q", entity.Key)
			}
			snapshot.Entities[entity.Key] = entity
		}
		for _, zone := range page.Zones {
			if _, exists := snapshot.Zones[zone.ID]; exists {
				return Snapshot{}, fmt.Errorf("oracle: duplicate zone id %q", zone.ID)
			}
			snapshot.Zones[zone.ID] = zone
		}
		for _, link := range page.Links {
			if _, exists := snapshot.Links[link.ID]; exists {
				return Snapshot{}, fmt.Errorf("oracle: duplicate link id %q", link.ID)
			}
			snapshot.Links[link.ID] = link
		}
		for _, alert := range page.Alerts {
			if _, exists := snapshot.Alerts[alert.ID]; exists {
				return Snapshot{}, fmt.Errorf("oracle: duplicate alert id %q", alert.ID)
			}
			snapshot.Alerts[alert.ID] = alert
		}
		covered += len(page.Entities) + len(page.Zones) + len(page.Links) + len(page.Alerts)

		if page.Done {
			if page.NextCursor != nil {
				return Snapshot{}, fmt.Errorf("oracle: final page has next_cursor %d", *page.NextCursor)
			}
			if index != len(pages)-1 {
				return Snapshot{}, fmt.Errorf("oracle: page %d is done before the last page", index)
			}
		} else {
			if page.NextCursor == nil {
				return Snapshot{}, fmt.Errorf("oracle: page %d has no next_cursor", index)
			}
			if *page.NextCursor <= page.Cursor {
				return Snapshot{}, fmt.Errorf("oracle: page %d next_cursor %d does not advance", index, *page.NextCursor)
			}
			expectedCursor = *page.NextCursor
		}
	}

	if last := pages[len(pages)-1]; !last.Done {
		return Snapshot{}, fmt.Errorf("oracle: pages ended without done")
	}
	if covered != first.Total {
		return Snapshot{}, fmt.Errorf("oracle: pages contain %d records, total is %d", covered, first.Total)
	}
	return snapshot, nil
}

// Compare returns nil when got and want describe the same oracle state.
// Nil and empty badge, tag and flag collections compare equal.
func Compare(got, want Snapshot) error {
	if got.Ctx != want.Ctx {
		return fmt.Errorf("ctx = %q, want %q", got.Ctx, want.Ctx)
	}
	if got.Generation != want.Generation {
		return fmt.Errorf("generation = %d, want %d", got.Generation, want.Generation)
	}
	if got.Frozen != want.Frozen {
		return fmt.Errorf("frozen = %t, want %t", got.Frozen, want.Frozen)
	}
	if len(got.Entities) != len(want.Entities) {
		return fmt.Errorf("entity count = %d, want %d", len(got.Entities), len(want.Entities))
	}
	if len(got.Zones) != len(want.Zones) {
		return fmt.Errorf("zone count = %d, want %d", len(got.Zones), len(want.Zones))
	}
	if len(got.Links) != len(want.Links) {
		return fmt.Errorf("link count = %d, want %d", len(got.Links), len(want.Links))
	}
	if len(got.Alerts) != len(want.Alerts) {
		return fmt.Errorf("alert count = %d, want %d", len(got.Alerts), len(want.Alerts))
	}

	for key, wantEntity := range want.Entities {
		gotEntity, ok := got.Entities[key]
		if !ok {
			return fmt.Errorf("entity %q is missing", key)
		}
		if err := compareEntity(gotEntity, wantEntity); err != nil {
			return fmt.Errorf("entity %q: %w", key, err)
		}
	}
	for id, wantZone := range want.Zones {
		gotZone, ok := got.Zones[id]
		if !ok {
			return fmt.Errorf("zone %q is missing", id)
		}
		if err := compareZone(gotZone, wantZone); err != nil {
			return fmt.Errorf("zone %q: %w", id, err)
		}
	}
	for id, wantLink := range want.Links {
		gotLink, ok := got.Links[id]
		if !ok {
			return fmt.Errorf("link %q is missing", id)
		}
		if err := compareLink(gotLink, wantLink); err != nil {
			return fmt.Errorf("link %q: %w", id, err)
		}
	}
	for id, wantAlert := range want.Alerts {
		gotAlert, ok := got.Alerts[id]
		if !ok {
			return fmt.Errorf("alert %q is missing", id)
		}
		if err := compareAlert(gotAlert, wantAlert); err != nil {
			return fmt.Errorf("alert %q: %w", id, err)
		}
	}
	return nil
}

func compareEntity(got, want Entity) error {
	switch {
	case got.Key != want.Key:
		return fmt.Errorf("key = %q, want %q", got.Key, want.Key)
	case got.Proto != want.Proto:
		return fmt.Errorf("proto = %q, want %q", got.Proto, want.Proto)
	case got.Position != want.Position:
		return fmt.Errorf("position = %+v, want %+v", got.Position, want.Position)
	case got.Status != want.Status:
		return fmt.Errorf("status = %q, want %q", got.Status, want.Status)
	case got.Gen != want.Gen:
		return fmt.Errorf("gen = %d, want %d", got.Gen, want.Gen)
	case got.Label != want.Label:
		return fmt.Errorf("label = %q, want %q", got.Label, want.Label)
	case got.Dir != want.Dir:
		return fmt.Errorf("dir = %d, want %d", got.Dir, want.Dir)
	case !equalStrings(got.Badges, want.Badges):
		return fmt.Errorf("badges = %v, want %v", got.Badges, want.Badges)
	case !equalStringMap(got.Tags, want.Tags):
		return fmt.Errorf("tags = %v, want %v", got.Tags, want.Tags)
	case !equalStrings(got.Items, want.Items):
		return fmt.Errorf("items = %v, want %v", got.Items, want.Items)
	case want.Tint != nil && !equalTint(got.Tint, want.Tint):
		return fmt.Errorf("tint = %+v, want %+v", got.Tint, want.Tint)
	case want.Appearance != nil && !equalAppearance(got.Appearance, want.Appearance):
		return fmt.Errorf("appearance = %+v, want %+v", got.Appearance, want.Appearance)
	}
	return nil
}

// equalAppearance compares the semantic visual state, not the process-local
// render-object ids or nil-versus-empty collection encodings.
func equalAppearance(a, b *Appearance) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Mode == b.Mode &&
		a.Working == b.Working &&
		a.Ghost == b.Ghost &&
		a.Tinted == b.Tinted &&
		equalTint(a.Tint, b.Tint) &&
		a.Deconstructing == b.Deconstructing &&
		a.Fire == b.Fire &&
		a.Explosion == b.Explosion &&
		a.Explosions == b.Explosions &&
		a.RestartCount == b.RestartCount &&
		equalStrings(a.BadgeSprites, b.BadgeSprites) &&
		a.NativeStatus == b.NativeStatus &&
		a.DisabledByScript == b.DisabledByScript
}

func compareZone(got, want Zone) error {
	switch {
	case got.ID != want.ID:
		return fmt.Errorf("id = %q, want %q", got.ID, want.ID)
	case got.Key != want.Key:
		return fmt.Errorf("key = %q, want %q", got.Key, want.Key)
	case got.Kind != want.Kind:
		return fmt.Errorf("kind = %q, want %q", got.Kind, want.Kind)
	case got.Proto != want.Proto:
		return fmt.Errorf("proto = %q, want %q", got.Proto, want.Proto)
	case got.Rect != want.Rect:
		return fmt.Errorf("rect = %+v, want %+v", got.Rect, want.Rect)
	case got.Position != want.Position:
		return fmt.Errorf("position = %+v, want %+v", got.Position, want.Position)
	case got.Label != want.Label:
		return fmt.Errorf("label = %q, want %q", got.Label, want.Label)
	case got.Status != want.Status:
		return fmt.Errorf("status = %q, want %q", got.Status, want.Status)
	case got.Gen != want.Gen:
		return fmt.Errorf("gen = %d, want %d", got.Gen, want.Gen)
	case !equalStrings(got.Badges, want.Badges):
		return fmt.Errorf("badges = %v, want %v", got.Badges, want.Badges)
	case !equalStrings(got.Flags, want.Flags):
		return fmt.Errorf("flags = %v, want %v", got.Flags, want.Flags)
	case !equalTint(got.Tint, want.Tint):
		return fmt.Errorf("tint = %+v, want %+v", got.Tint, want.Tint)
	}
	return nil
}

func compareLink(got, want Link) error {
	switch {
	case got.ID != want.ID:
		return fmt.Errorf("id = %q, want %q", got.ID, want.ID)
	case got.Key != want.Key:
		return fmt.Errorf("key = %q, want %q", got.Key, want.Key)
	case got.From != want.From:
		return fmt.Errorf("from = %q, want %q", got.From, want.From)
	case got.To != want.To:
		return fmt.Errorf("to = %q, want %q", got.To, want.To)
	case got.Style != want.Style:
		return fmt.Errorf("style = %q, want %q", got.Style, want.Style)
	}
	return nil
}

func compareAlert(got, want Alert) error {
	switch {
	case got.ID != want.ID:
		return fmt.Errorf("id = %q, want %q", got.ID, want.ID)
	case got.Key != want.Key:
		return fmt.Errorf("key = %q, want %q", got.Key, want.Key)
	case got.Severity != want.Severity:
		return fmt.Errorf("severity = %q, want %q", got.Severity, want.Severity)
	case got.Text != want.Text:
		return fmt.Errorf("text = %q, want %q", got.Text, want.Text)
	case got.TTL != want.TTL:
		return fmt.Errorf("ttl = %d, want %d", got.TTL, want.TTL)
	}
	return nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

func equalTint(a, b *Tint) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
