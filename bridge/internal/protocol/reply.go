package protocol

import (
	"encoding/json"
	"fmt"
)

// ApplyError is one rejected op in a /kt-apply reply. Op is the 1-based
// position of the op in the envelope, matching the order the bridge sent.
type ApplyError struct {
	Op      int    `json:"op"`
	Message string `json:"message"`
}

// ApplyReply is the acknowledgement returned by /kt-apply:
//
//	{"seq":1042,"applied":3,"errors":[{"op":2,"message":"unknown op"}]}
//
// Applied is the number of ops applied successfully; errors are reported per
// op and the rest of the envelope is still applied.
type ApplyReply struct {
	Seq     uint64       `json:"seq"`
	Applied int          `json:"applied"`
	Errors  []ApplyError `json:"errors"`
}

// OK reports whether the mod accepted every op.
func (r ApplyReply) OK() bool { return len(r.Errors) == 0 }

// ParseApplyReply decodes the JSON returned by /kt-apply. The trailing
// newline rcon.print appends is tolerated.
func ParseApplyReply(payload string) (ApplyReply, error) {
	var reply ApplyReply
	if err := json.Unmarshal([]byte(payload), &reply); err != nil {
		return ApplyReply{}, fmt.Errorf("protocol: decode /kt-apply reply: %w", err)
	}
	if reply.Errors == nil {
		reply.Errors = []ApplyError{}
	}
	return reply, nil
}

// DecodeApplyReply is an alias for ParseApplyReply.
func DecodeApplyReply(payload string) (ApplyReply, error) { return ParseApplyReply(payload) }
