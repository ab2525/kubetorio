// Package protocol defines the Kubetorio wire protocol: the envelope, the
// typed ops and events from spec section 6, their zlib+base64 encoding, and
// the /kt-hello handshake shared with the Factorio mod.
package protocol

//go:generate go run ./cmd/protodoc -o ../../../docs/PROTOCOL.md

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Protocol version spoken by this bridge. The major version must match the
// mod's major version; minor differences are compatible.
const (
	// ModName is the only mod allowed to answer the handshake.
	ModName = "kubetorio"

	Major   = 1
	Minor   = 0
	Version = "1.0"

	// EnvelopeVersion is the value of an envelope's v field. It must match
	// exactly; it is the protocol major version.
	EnvelopeVersion = Major

	// DefaultMaxCommandBytes is the default cap on an encoded /kt-apply
	// payload. S1 measured no transport need for more than 3500 bytes, and
	// the cap keeps each command within one tick.
	DefaultMaxCommandBytes = 3500
)

// Hello is the JSON document returned by /kt-hello.
type Hello struct {
	Mod             string            `json:"mod"`
	ModVersion      string            `json:"mod_version"`
	ProtocolVersion string            `json:"protocol_version"`
	Generations     map[string]uint64 `json:"generations"`
}

// MajorMismatchError reports a refused handshake.
type MajorMismatchError struct {
	Bridge string
	Mod    string
}

func (e *MajorMismatchError) Error() string {
	return fmt.Sprintf("major protocol mismatch: bridge speaks %s, mod speaks %s", e.Bridge, e.Mod)
}

// ParseHello decodes a /kt-hello response.
func ParseHello(payload string) (Hello, error) {
	var h Hello
	if err := json.Unmarshal([]byte(payload), &h); err != nil {
		return Hello{}, fmt.Errorf("decode /kt-hello response: %w", err)
	}
	if h.Mod != ModName {
		return Hello{}, fmt.Errorf("decode /kt-hello response: unexpected mod %q", h.Mod)
	}
	if h.ProtocolVersion == "" {
		return Hello{}, fmt.Errorf("decode /kt-hello response: missing protocol_version")
	}
	return h, nil
}

// CheckCompatible refuses a major protocol mismatch.
func (h Hello) CheckCompatible() error {
	major, _, err := ParseVersion(h.ProtocolVersion)
	if err != nil {
		return err
	}
	if major != Major {
		return &MajorMismatchError{Bridge: Version, Mod: h.ProtocolVersion}
	}
	return nil
}

// ParseVersion parses "major" or "major.minor".
func ParseVersion(v string) (int, int, error) {
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 2 {
		return 0, 0, fmt.Errorf("invalid protocol version %q", v)
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return 0, 0, fmt.Errorf("invalid protocol version %q", v)
	}
	minor := 0
	if len(parts) == 2 {
		minor, err = strconv.Atoi(parts[1])
		if err != nil || minor < 0 {
			return 0, 0, fmt.Errorf("invalid protocol version %q", v)
		}
	}
	return major, minor, nil
}
