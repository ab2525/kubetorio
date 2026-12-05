package protocol

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Event names from spec section 6.3.
const (
	EventIntent      = "intent"
	EventGUIRequest  = "gui.request"
	EventPlayerJoin  = "player.join"
	EventPlayerLeave = "player.leave"
)

// Event is something that originated in the game and was queued in the mod's
// outbox. The concrete types are the events below.
type Event interface {
	EventName() string
	isEvent()
}

// Intent reports a player action that needs a bridge decision.
type Intent struct {
	ID      string         `json:"id" doc:"Intent identifier"`
	Player  string         `json:"player" doc:"Factorio username"`
	Ctx     string         `json:"ctx" doc:"Kube context name"`
	Action  string         `json:"action" doc:"Requested action, for example delete-pod"`
	Targets []string       `json:"targets" doc:"Affected entity keys"`
	Params  map[string]any `json:"params" doc:"Action parameters"`
}

// GUIRequest asks for an inspect or logs payload.
type GUIRequest struct {
	ReqID  string `json:"req_id" doc:"Request identifier, echoed by gui.data"`
	Player string `json:"player" doc:"Factorio username"`
	Ctx    string `json:"ctx" doc:"Kube context name"`
	Key    string `json:"key" doc:"Entity key being inspected"`
	What   string `json:"what" doc:"One of describe, events or logs"`
}

// PlayerJoin reports a player joining the server.
type PlayerJoin struct {
	Player string `json:"player" doc:"Factorio username"`
}

// PlayerLeave reports a player leaving the server.
type PlayerLeave struct {
	Player string `json:"player" doc:"Factorio username"`
}

// Aliases with an Event suffix keep call sites readable either way.
type (
	IntentEvent      = Intent
	GUIRequestEvent  = GUIRequest
	PlayerJoinEvent  = PlayerJoin
	PlayerLeaveEvent = PlayerLeave
)

func (Intent) EventName() string      { return EventIntent }
func (GUIRequest) EventName() string  { return EventGUIRequest }
func (PlayerJoin) EventName() string  { return EventPlayerJoin }
func (PlayerLeave) EventName() string { return EventPlayerLeave }

func (Intent) isEvent()      {}
func (GUIRequest) isEvent()  {}
func (PlayerJoin) isEvent()  {}
func (PlayerLeave) isEvent() {}

func (e Intent) MarshalJSON() ([]byte, error) {
	type plain Intent
	p := plain(e)
	if p.Targets == nil {
		p.Targets = []string{}
	}
	if p.Params == nil {
		p.Params = map[string]any{}
	}
	return marshalEvent(EventIntent, p)
}
func (e GUIRequest) MarshalJSON() ([]byte, error) {
	type plain GUIRequest
	return marshalEvent(EventGUIRequest, plain(e))
}
func (e PlayerJoin) MarshalJSON() ([]byte, error) {
	type plain PlayerJoin
	return marshalEvent(EventPlayerJoin, plain(e))
}
func (e PlayerLeave) MarshalJSON() ([]byte, error) {
	type plain PlayerLeave
	return marshalEvent(EventPlayerLeave, plain(e))
}

// marshalEvent adds the discriminator while keeping the concrete struct's
// field order: {"event":"name", ...fields...}.
func marshalEvent(name string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(body) < 2 || body[0] != '{' {
		return nil, fmt.Errorf("protocol: %T does not marshal to an object", payload)
	}
	prefix := []byte(`{"event":` + strconv.Quote(name))
	if len(body) == 2 {
		return append(prefix, '}'), nil
	}
	out := make([]byte, 0, len(prefix)+len(body))
	out = append(out, prefix...)
	out = append(out, ',')
	out = append(out, body[1:]...)
	return out, nil
}

// DecodeEvent decodes one raw JSON event. It accepts the event name in
// "event" (the canonical field) or "type" for forward compatibility.
func DecodeEvent(raw json.RawMessage) (Event, error) {
	var head struct {
		Event string `json:"event"`
		Type  string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("protocol: decode event: %w", err)
	}
	name := head.Event
	if name == "" {
		name = head.Type
	}
	if name == "" {
		return nil, fmt.Errorf("protocol: event is missing the %q discriminator", "event")
	}

	var event Event
	switch name {
	case EventIntent:
		event = &Intent{}
	case EventGUIRequest:
		event = &GUIRequest{}
	case EventPlayerJoin:
		event = &PlayerJoin{}
	case EventPlayerLeave:
		event = &PlayerLeave{}
	default:
		return nil, fmt.Errorf("%w %q", ErrUnknownEvent, name)
	}
	if err := json.Unmarshal(raw, event); err != nil {
		return nil, fmt.Errorf("protocol: decode %s: %w", name, err)
	}
	return reflect.ValueOf(event).Elem().Interface().(Event), nil
}

// EncodeEvents encodes a batch of events exactly like an envelope: JSON, a
// zlib stream, then standard padded base64.
func EncodeEvents(events []Event) (string, error) {
	if events == nil {
		events = []Event{}
	}
	return compressJSON(events)
}

// DecodeEvents decodes a batch of events. It accepts the zlib+base64 form
// produced by EncodeEvents, a plain JSON array (as returned by /kt-poll), or
// an object with an "events" array.
func DecodeEvents(payload string) ([]Event, error) {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return nil, fmt.Errorf("protocol: empty event batch")
	}

	var raw []byte
	if trimmed[0] == '[' || trimmed[0] == '{' {
		raw = []byte(trimmed)
	} else {
		decoded, err := decompress(trimmed)
		if err != nil {
			return nil, fmt.Errorf("protocol: decode event batch: %w", err)
		}
		raw = []byte(strings.TrimSpace(string(decoded)))
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("protocol: empty event batch")
	}

	var entries []json.RawMessage
	if raw[0] == '{' {
		var wrapper struct {
			Events []json.RawMessage `json:"events"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return nil, fmt.Errorf("protocol: decode event batch: %w", err)
		}
		entries = wrapper.Events
	} else if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("protocol: decode event batch: %w", err)
	}

	events := make([]Event, 0, len(entries))
	for i, entry := range entries {
		event, err := DecodeEvent(entry)
		if err != nil {
			return nil, fmt.Errorf("event %d: %w", i+1, err)
		}
		events = append(events, event)
	}
	return events, nil
}

// EventSpec documents one event from spec section 6.3.
type EventSpec struct {
	Name        string
	Description string
	Fields      []FieldSpec
}

type eventRegistration struct {
	name        string
	description string
	sample      Event
}

var eventRegistrations = []eventRegistration{
	{EventIntent, "A player action waiting for a bridge decision.", Intent{}},
	{EventGUIRequest, "A request for an inspect or logs payload.", GUIRequest{}},
	{EventPlayerJoin, "A player joined the server.", PlayerJoin{}},
	{EventPlayerLeave, "A player left the server.", PlayerLeave{}},
}

// EventSpecs returns the event catalogue used to generate PROTOCOL.md.
func EventSpecs() []EventSpec {
	specs := make([]EventSpec, 0, len(eventRegistrations))
	for _, reg := range eventRegistrations {
		specs = append(specs, EventSpec{
			Name:        reg.name,
			Description: reg.description,
			Fields:      fieldSpecs(reflect.TypeOf(reg.sample)),
		})
	}
	return specs
}
