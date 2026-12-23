package protocol

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Op names from spec section 6.2.
const (
	OpSurfaceEnsure = "surface.ensure"
	OpCtxState      = "ctx.state"
	OpZoneUpsert    = "zone.upsert"
	OpZoneRemove    = "zone.remove"
	OpEntUpsert     = "ent.upsert"
	OpEntStatus     = "ent.status"
	OpEntRemove     = "ent.remove"
	OpBeltLoad      = "belt.load"
	OpLinkUpsert    = "link.upsert"
	OpLinkRemove    = "link.remove"
	OpAlert         = "alert"
	OpIntentResult  = "intent.result"
	OpGUIData       = "gui.data"
	OpResyncBegin   = "resync.begin"
	OpResyncEnd     = "resync.end"
)

// Op is one idempotent, keyed operation applied by the mod. Implementations
// are the concrete operation types below; the set is sealed so an envelope
// can always be marshalled to the documented wire format.
type Op interface {
	OpName() string
	isOp()
}

// Position is a map position in tiles.
type Position struct {
	X float64 `json:"x" doc:"Horizontal position in tiles"`
	Y float64 `json:"y" doc:"Vertical position in tiles"`
}

// Pos is a shorthand alias for Position.
type Pos = Position

// Rect is an axis-aligned rectangle in tiles. X and Y are the top-left
// corner; W and H are the width and height.
type Rect struct {
	X float64 `json:"x" doc:"Left edge in tiles"`
	Y float64 `json:"y" doc:"Top edge in tiles"`
	W float64 `json:"w" doc:"Width in tiles"`
	H float64 `json:"h" doc:"Height in tiles"`
}

// Tint is an RGBA colour. Components are in the 0..1 range used by Factorio.
type Tint struct {
	R float64 `json:"r" doc:"Red component, 0..1"`
	G float64 `json:"g" doc:"Green component, 0..1"`
	B float64 `json:"b" doc:"Blue component, 0..1"`
	A float64 `json:"a" doc:"Alpha component, 0..1"`
}

// SurfaceEnsure creates the surface for a context if it is missing.
type SurfaceEnsure struct {
	Ctx   string `json:"ctx" doc:"Kube context name"`
	Label string `json:"label" doc:"Human-readable surface label"`
}

// CtxState updates the plaza display and freezes intents while disconnected.
type CtxState struct {
	Ctx           string `json:"ctx" doc:"Kube context name"`
	Connected     bool   `json:"connected" doc:"Whether the cluster connection is healthy"`
	ServerVersion string `json:"server_version" doc:"Kubernetes server version"`
	Mode          string `json:"mode" doc:"Context mode: observe, dryrun or operate"`
}

// ZoneUpsert creates or updates a district: tiles, border, nameplate, map tag
// and an optional large caption.
type ZoneUpsert struct {
	Ctx   string   `json:"ctx" doc:"Kube context name"`
	ID    string   `json:"id" doc:"Stable zone identifier"`
	Kind  string   `json:"kind" doc:"Zone kind, for example namespace or node-yard"`
	Rect  Rect     `json:"rect" doc:"Plot rectangle in tiles"`
	Label string   `json:"label" doc:"Display label"`
	Tint  Tint     `json:"tint" doc:"Zone tint"`
	Flags []string `json:"flags" doc:"Implementation flags understood by the mod"`

	Caption     string  `json:"caption,omitempty" doc:"Optional large text above the plot, readable when zoomed out; cut with … to the plot's width. Absent or empty draws none and removes an earlier one"`
	CaptionSize float64 `json:"caption_size,omitempty" yaml:"caption_size" doc:"Optional caption text scale, above 0; 5 when absent"`
}

// ZoneRemove clears a zone's plot.
type ZoneRemove struct {
	Ctx string `json:"ctx" doc:"Kube context name"`
	ID  string `json:"id" doc:"Stable zone identifier"`
}

// EntUpsert creates or updates one tracked entity.
type EntUpsert struct {
	Ctx    string            `json:"ctx" doc:"Kube context name"`
	Key    string            `json:"key" doc:"Entity key: <kind>/<uid>, scoped by ctx"`
	Proto  string            `json:"proto" doc:"kt-* prototype name"`
	Pos    Position          `json:"pos" doc:"Absolute map position"`
	Dir    int               `json:"dir" doc:"Factorio direction, 0..15"`
	Label  string            `json:"label" doc:"Display label"`
	Status string            `json:"status" doc:"Render status such as running or pending"`
	Badges []string          `json:"badges" doc:"Badge identifiers"`
	Tags   map[string]string `json:"tags" doc:"Opaque display tags, for example namespace"`
}

// EntStatus is the cheap status-only update for a tracked entity.
type EntStatus struct {
	Ctx    string   `json:"ctx" doc:"Kube context name"`
	Key    string   `json:"key" doc:"Entity key"`
	Status string   `json:"status" doc:"Render status"`
	Badges []string `json:"badges" doc:"Badge identifiers"`
}

// EntRemove removes a tracked entity, optionally with a cosmetic effect.
type EntRemove struct {
	Ctx    string `json:"ctx" doc:"Kube context name"`
	Key    string `json:"key" doc:"Entity key"`
	Effect string `json:"effect" doc:"Optional cosmetic effect name"`
}

// BeltLoad sets the complete list of items shown riding on a kt-belt entity.
type BeltLoad struct {
	Ctx   string   `json:"ctx" doc:"Kube context name"`
	Key   string   `json:"key" doc:"Entity key of a kt-belt"`
	Items []string `json:"items" doc:"Factorio item names in slot order; replaces the previous load, empty clears it"`
}

// LinkUpsert creates or updates a drawn line between two entity keys.
type LinkUpsert struct {
	Ctx   string `json:"ctx" doc:"Kube context name"`
	ID    string `json:"id" doc:"Stable link identifier"`
	From  string `json:"from" doc:"Source entity key"`
	To    string `json:"to" doc:"Target entity key"`
	Style string `json:"style" doc:"Line style"`
}

// LinkRemove removes a drawn line.
type LinkRemove struct {
	Ctx string `json:"ctx" doc:"Kube context name"`
	ID  string `json:"id" doc:"Stable link identifier"`
}

// Alert raises a map alert at an involved object.
type Alert struct {
	Ctx      string `json:"ctx" doc:"Kube context name"`
	Key      string `json:"key" doc:"Entity key the alert belongs to"`
	Severity string `json:"severity" doc:"Alert severity"`
	Text     string `json:"text" doc:"Player-visible alert text"`
	TTL      int    `json:"ttl" doc:"Time to live in seconds"`
}

// IntentResult resolves a pending intent in the player UI.
type IntentResult struct {
	ID     string `json:"id" doc:"Intent identifier"`
	State  string `json:"state" doc:"New intent state"`
	Reason string `json:"reason" doc:"Player-visible explanation"`
}

// GUIData answers an inspect or logs request. Payload is plain JSON data;
// it must not contain secret values because every client receives it.
type GUIData struct {
	ReqID   string `json:"req_id" doc:"Request identifier from gui.request"`
	Player  string `json:"player" doc:"Factorio username the answer is for"`
	Payload any    `json:"payload" doc:"JSON answer payload"`
}

// ResyncBegin starts a mark-and-sweep generation for a context.
type ResyncBegin struct {
	Ctx        string `json:"ctx" doc:"Kube context name"`
	Generation uint64 `json:"generation" doc:"Monotonically increasing generation"`
}

// ResyncEnd removes everything not touched in the generation.
type ResyncEnd struct {
	Ctx        string `json:"ctx" doc:"Kube context name"`
	Generation uint64 `json:"generation" doc:"Generation started by resync.begin"`
}

// Aliases with an Op suffix keep call sites readable either way.
type (
	SurfaceEnsureOp = SurfaceEnsure
	CtxStateOp      = CtxState
	ZoneUpsertOp    = ZoneUpsert
	ZoneRemoveOp    = ZoneRemove
	EntUpsertOp     = EntUpsert
	EntStatusOp     = EntStatus
	EntRemoveOp     = EntRemove
	BeltLoadOp      = BeltLoad
	LinkUpsertOp    = LinkUpsert
	LinkRemoveOp    = LinkRemove
	AlertOp         = Alert
	IntentResultOp  = IntentResult
	GUIDataOp       = GUIData
	ResyncBeginOp   = ResyncBegin
	ResyncEndOp     = ResyncEnd
)

func (SurfaceEnsure) OpName() string { return OpSurfaceEnsure }
func (CtxState) OpName() string      { return OpCtxState }
func (ZoneUpsert) OpName() string    { return OpZoneUpsert }
func (ZoneRemove) OpName() string    { return OpZoneRemove }
func (EntUpsert) OpName() string     { return OpEntUpsert }
func (EntStatus) OpName() string     { return OpEntStatus }
func (EntRemove) OpName() string     { return OpEntRemove }
func (BeltLoad) OpName() string      { return OpBeltLoad }
func (LinkUpsert) OpName() string    { return OpLinkUpsert }
func (LinkRemove) OpName() string    { return OpLinkRemove }
func (Alert) OpName() string         { return OpAlert }
func (IntentResult) OpName() string  { return OpIntentResult }
func (GUIData) OpName() string       { return OpGUIData }
func (ResyncBegin) OpName() string   { return OpResyncBegin }
func (ResyncEnd) OpName() string     { return OpResyncEnd }

func (SurfaceEnsure) isOp() {}
func (CtxState) isOp()      {}
func (ZoneUpsert) isOp()    {}
func (ZoneRemove) isOp()    {}
func (EntUpsert) isOp()     {}
func (EntStatus) isOp()     {}
func (EntRemove) isOp()     {}
func (BeltLoad) isOp()      {}
func (LinkUpsert) isOp()    {}
func (LinkRemove) isOp()    {}
func (Alert) isOp()         {}
func (IntentResult) isOp()  {}
func (GUIData) isOp()       {}
func (ResyncBegin) isOp()   {}
func (ResyncEnd) isOp()     {}

func (o SurfaceEnsure) MarshalJSON() ([]byte, error) {
	type plain SurfaceEnsure
	return marshalOp(OpSurfaceEnsure, plain(o))
}
func (o CtxState) MarshalJSON() ([]byte, error) {
	type plain CtxState
	return marshalOp(OpCtxState, plain(o))
}
func (o ZoneUpsert) MarshalJSON() ([]byte, error) {
	type plain ZoneUpsert
	p := plain(o)
	if p.Flags == nil {
		p.Flags = []string{}
	}
	return marshalOp(OpZoneUpsert, p)
}
func (o ZoneRemove) MarshalJSON() ([]byte, error) {
	type plain ZoneRemove
	return marshalOp(OpZoneRemove, plain(o))
}
func (o EntUpsert) MarshalJSON() ([]byte, error) {
	type plain EntUpsert
	p := plain(o)
	if p.Badges == nil {
		p.Badges = []string{}
	}
	if p.Tags == nil {
		p.Tags = map[string]string{}
	}
	return marshalOp(OpEntUpsert, p)
}
func (o EntStatus) MarshalJSON() ([]byte, error) {
	type plain EntStatus
	p := plain(o)
	if p.Badges == nil {
		p.Badges = []string{}
	}
	return marshalOp(OpEntStatus, p)
}
func (o EntRemove) MarshalJSON() ([]byte, error) {
	type plain EntRemove
	return marshalOp(OpEntRemove, plain(o))
}
func (o BeltLoad) MarshalJSON() ([]byte, error) {
	type plain BeltLoad
	p := plain(o)
	if p.Items == nil {
		p.Items = []string{}
	}
	return marshalOp(OpBeltLoad, p)
}
func (o LinkUpsert) MarshalJSON() ([]byte, error) {
	type plain LinkUpsert
	return marshalOp(OpLinkUpsert, plain(o))
}
func (o LinkRemove) MarshalJSON() ([]byte, error) {
	type plain LinkRemove
	return marshalOp(OpLinkRemove, plain(o))
}
func (o Alert) MarshalJSON() ([]byte, error) {
	type plain Alert
	return marshalOp(OpAlert, plain(o))
}
func (o IntentResult) MarshalJSON() ([]byte, error) {
	type plain IntentResult
	return marshalOp(OpIntentResult, plain(o))
}
func (o GUIData) MarshalJSON() ([]byte, error) {
	type plain GUIData
	return marshalOp(OpGUIData, plain(o))
}
func (o ResyncBegin) MarshalJSON() ([]byte, error) {
	type plain ResyncBegin
	return marshalOp(OpResyncBegin, plain(o))
}
func (o ResyncEnd) MarshalJSON() ([]byte, error) {
	type plain ResyncEnd
	return marshalOp(OpResyncEnd, plain(o))
}

// marshalOp adds the discriminator while keeping the concrete struct's field
// order: {"op":"name", ...fields...}.
func marshalOp(name string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(body) < 2 || body[0] != '{' {
		return nil, fmt.Errorf("protocol: %T does not marshal to an object", payload)
	}
	prefix := []byte(`{"op":` + strconv.Quote(name))
	if len(body) == 2 {
		return append(prefix, '}'), nil
	}
	out := make([]byte, 0, len(prefix)+len(body))
	out = append(out, prefix...)
	out = append(out, ',')
	out = append(out, body[1:]...)
	return out, nil
}

// DecodeOp decodes one raw JSON op, including its op discriminator.
func DecodeOp(raw json.RawMessage) (Op, error) {
	var head struct {
		Op string `json:"op"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("protocol: decode op: %w", err)
	}
	if head.Op == "" {
		return nil, fmt.Errorf("protocol: op is missing the %q discriminator", "op")
	}

	var op Op
	switch head.Op {
	case OpSurfaceEnsure:
		op = &SurfaceEnsure{}
	case OpCtxState:
		op = &CtxState{}
	case OpZoneUpsert:
		op = &ZoneUpsert{}
	case OpZoneRemove:
		op = &ZoneRemove{}
	case OpEntUpsert:
		op = &EntUpsert{}
	case OpEntStatus:
		op = &EntStatus{}
	case OpEntRemove:
		op = &EntRemove{}
	case OpBeltLoad:
		op = &BeltLoad{}
	case OpLinkUpsert:
		op = &LinkUpsert{}
	case OpLinkRemove:
		op = &LinkRemove{}
	case OpAlert:
		op = &Alert{}
	case OpIntentResult:
		op = &IntentResult{}
	case OpGUIData:
		op = &GUIData{}
	case OpResyncBegin:
		op = &ResyncBegin{}
	case OpResyncEnd:
		op = &ResyncEnd{}
	default:
		return nil, fmt.Errorf("%w %q", ErrUnknownOp, head.Op)
	}
	if err := json.Unmarshal(raw, op); err != nil {
		return nil, fmt.Errorf("protocol: decode %s: %w", head.Op, err)
	}
	return reflect.ValueOf(op).Elem().Interface().(Op), nil
}

// FieldSpec documents one field of an op or event.
type FieldSpec struct {
	Name        string
	Type        string
	Description string
}

// OpSpec documents one op from spec section 6.2.
type OpSpec struct {
	Name        string
	Description string
	Fields      []FieldSpec
}

type opRegistration struct {
	name        string
	description string
	sample      Op
}

var opRegistrations = []opRegistration{
	{OpSurfaceEnsure, "Create the context surface if it is missing.", SurfaceEnsure{}},
	{OpCtxState, "Update the plaza display; freeze intents while disconnected.", CtxState{}},
	{OpZoneUpsert, "Create or update a district: tiles, border, nameplate, map tag and an optional large caption.", ZoneUpsert{}},
	{OpZoneRemove, "Clear a district plot.", ZoneRemove{}},
	{OpEntUpsert, "Create or update one entity.", EntUpsert{}},
	{OpEntStatus, "Cheap status-only update for one entity.", EntStatus{}},
	{OpEntRemove, "Remove one entity, with an optional cosmetic effect.", EntRemove{}},
	{OpBeltLoad, "Set the items shown riding on one kt-belt. The mod draws at most 8 per belt; a longer list shows the first 8 and is reported in the reply's `errors`. Items are cosmetic, stay until the next load, and leave with the belt.", BeltLoad{}},
	{OpLinkUpsert, "Create or update a drawn line between two entities.", LinkUpsert{}},
	{OpLinkRemove, "Remove a drawn line.", LinkRemove{}},
	{OpAlert, "Raise a map alert at the involved object.", Alert{}},
	{OpIntentResult, "Resolve a pending intent in the player UI.", IntentResult{}},
	{OpGUIData, "Answer an inspect or logs request. Never carries secret values.", GUIData{}},
	{OpResyncBegin, "Begin mark-and-sweep: bump the context generation.", ResyncBegin{}},
	{OpResyncEnd, "End mark-and-sweep: remove anything not touched in this generation.", ResyncEnd{}},
}

// OpSpecs returns the op catalogue used to generate PROTOCOL.md. The order is
// the spec's order and is stable.
func OpSpecs() []OpSpec {
	specs := make([]OpSpec, 0, len(opRegistrations))
	for _, reg := range opRegistrations {
		specs = append(specs, OpSpec{
			Name:        reg.name,
			Description: reg.description,
			Fields:      fieldSpecs(reflect.TypeOf(reg.sample)),
		})
	}
	return specs
}

func fieldSpecs(t reflect.Type) []FieldSpec {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	fields := make([]FieldSpec, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		fields = append(fields, FieldSpec{
			Name:        name,
			Type:        fieldTypeName(field.Type),
			Description: field.Tag.Get("doc"),
		})
	}
	return fields
}

func fieldTypeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "integer"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice:
		return "[]" + fieldTypeName(t.Elem())
	case reflect.Map:
		return "map<" + fieldTypeName(t.Key()) + ", " + fieldTypeName(t.Elem()) + ">"
	case reflect.Interface:
		return "any"
	case reflect.Struct:
		return t.Name()
	default:
		return t.String()
	}
}
