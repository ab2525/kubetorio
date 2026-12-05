package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrVersionMismatch means an envelope's v is not the protocol major.
	ErrVersionMismatch = errors.New("protocol: envelope version mismatch")
	// ErrUnknownOp means an envelope contains an op the bridge does not know.
	ErrUnknownOp = errors.New("protocol: unknown op")
	// ErrUnknownEvent means an event batch contains an unknown event name.
	ErrUnknownEvent = errors.New("protocol: unknown event")
	// ErrInvalidEnvelope means an envelope is structurally invalid.
	ErrInvalidEnvelope = errors.New("protocol: invalid envelope")
)

// Envelope is the bridge-to-mod payload of /kt-apply.
//
//	{"v":1,"seq":1042,"ops":[ ... ]}
//
// V is the protocol major version and must match exactly. Seq identifies the
// command for its acknowledgement. Ops are applied in order and are
// idempotent, so delivery is at-least-once.
type Envelope struct {
	V   int    `json:"v"`
	Seq uint64 `json:"seq"`
	Ops []Op   `json:"ops"`
}

// NewEnvelope builds an envelope with the current protocol version.
func NewEnvelope(seq uint64, ops ...Op) Envelope {
	return Envelope{V: EnvelopeVersion, Seq: seq, Ops: ops}
}

// MarshalJSON keeps an omitted v at the current version and encodes an empty
// op list as [] rather than null.
func (e Envelope) MarshalJSON() ([]byte, error) {
	v := e.V
	if v == 0 {
		v = EnvelopeVersion
	}
	ops := e.Ops
	if ops == nil {
		ops = []Op{}
	}
	return json.Marshal(struct {
		V   int    `json:"v"`
		Seq uint64 `json:"seq"`
		Ops []Op   `json:"ops"`
	}{V: v, Seq: e.Seq, Ops: ops})
}

// UnmarshalJSON decodes and validates an envelope. It rejects a v that does
// not match exactly and any op it cannot type.
func (e *Envelope) UnmarshalJSON(data []byte) error {
	var wire struct {
		V   *int              `json:"v"`
		Seq uint64            `json:"seq"`
		Ops []json.RawMessage `json:"ops"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if wire.V == nil {
		return fmt.Errorf("%w: missing v", ErrInvalidEnvelope)
	}
	if *wire.V != EnvelopeVersion {
		return fmt.Errorf("%w: bridge speaks %d, payload has %d", ErrVersionMismatch, EnvelopeVersion, *wire.V)
	}
	ops := make([]Op, 0, len(wire.Ops))
	for i, raw := range wire.Ops {
		op, err := DecodeOp(raw)
		if err != nil {
			return fmt.Errorf("op %d: %w", i+1, err)
		}
		ops = append(ops, op)
	}
	e.V = *wire.V
	e.Seq = wire.Seq
	e.Ops = ops
	return nil
}

// Encode marshals an envelope, compresses it as a zlib stream (RFC 1950),
// then encodes it with standard padded base64. This is the encoding S3
// verified against helpers.decode_string.
func Encode(e Envelope) (string, error) {
	if e.V == 0 {
		e.V = EnvelopeVersion
	}
	if e.V != EnvelopeVersion {
		return "", fmt.Errorf("%w: bridge speaks %d, envelope has %d", ErrVersionMismatch, EnvelopeVersion, e.V)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return "", fmt.Errorf("protocol: marshal envelope: %w", err)
	}
	return compressBytes(raw)
}

// EncodeEnvelope is an alias for Encode.
func EncodeEnvelope(e Envelope) (string, error) { return Encode(e) }

// Decode reverses Encode: standard padded base64, then a zlib stream, then
// JSON. It validates v and every op.
func Decode(payload string) (Envelope, error) {
	raw, err := decompress(strings.TrimSpace(payload))
	if err != nil {
		return Envelope{}, fmt.Errorf("protocol: decode envelope: %w", err)
	}
	var e Envelope
	if err := json.Unmarshal(raw, &e); err != nil {
		return Envelope{}, err
	}
	return e, nil
}

// DecodeEnvelope is an alias for Decode.
