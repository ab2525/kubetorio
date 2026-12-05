package rcon

import (
	"errors"
	"fmt"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

var (
	// ErrOpTooLarge means one op cannot fit in an empty /kt-apply command.
	ErrOpTooLarge = errors.New("rcon: op exceeds max command bytes")
)

// ApplyCommand is one encoded /kt-apply command. Payload is the argument to
// the command, without the "/kt-apply " prefix.
type ApplyCommand struct {
	Seq     uint64
	Ops     []protocol.Op
	Payload string
}

// EncodeApplyCommands splits ops into commands whose encoded envelopes stay
// at or below maxCommandBytes. The first command uses
// seq and each following command increments it. A non-positive max uses
// DefaultMaxCommandBytes.
//
// The size check encodes the actual envelope, so it includes envelope
// overhead and zlib's real output rather than an estimate. Ops are never
// split; an op that does not fit in an empty command returns ErrOpTooLarge.
func EncodeApplyCommands(seq uint64, ops []protocol.Op, maxCommandBytes int) ([]ApplyCommand, error) {
	if maxCommandBytes <= 0 {
		maxCommandBytes = DefaultMaxCommandBytes
	}
	if len(ops) == 0 {
		return nil, nil
	}

	commands := make([]ApplyCommand, 0, 1)
	for start := 0; start < len(ops); {
		commandSeq := seq + uint64(len(commands))
		end := start
		payload := ""
		for end < len(ops) {
			candidate, err := protocol.Encode(protocol.Envelope{
				V:   protocol.EnvelopeVersion,
				Seq: commandSeq,
				Ops: ops[start : end+1],
			})
			if err != nil {
				return nil, err
			}
			if len(candidate) > maxCommandBytes {
				if end == start {
					return nil, fmt.Errorf("%w: %s needs %d bytes, limit is %d",
						ErrOpTooLarge, opName(ops[start]), len(candidate), maxCommandBytes)
				}
				break
			}
			payload = candidate
			end++
		}

		chunk := append([]protocol.Op(nil), ops[start:end]...)
		commands = append(commands, ApplyCommand{Seq: commandSeq, Ops: chunk, Payload: payload})
		start = end
	}
	return commands, nil
}

// ChunkCommands is EncodeApplyCommands without the per-command metadata.
func ChunkCommands(seq uint64, ops []protocol.Op, maxCommandBytes int) ([]string, error) {
	commands, err := EncodeApplyCommands(seq, ops, maxCommandBytes)
	if err != nil {
		return nil, err
	}
	payloads := make([]string, len(commands))
	for i, command := range commands {
		payloads[i] = command.Payload
	}
	return payloads, nil
}

// ChunkOps splits ops into groups that fit under maxCommandBytes. Grouping is
// computed with sequence zero; callers that need an exact fit for a specific
// sequence should use EncodeApplyCommands.
func ChunkOps(ops []protocol.Op, maxCommandBytes int) ([][]protocol.Op, error) {
	commands, err := EncodeApplyCommands(0, ops, maxCommandBytes)
	if err != nil {
		return nil, err
	}
	chunks := make([][]protocol.Op, len(commands))
	for i, command := range commands {
		chunks[i] = command.Ops
	}
	return chunks, nil
}

// Chunk is an alias for ChunkOps.
func Chunk(ops []protocol.Op, maxCommandBytes int) ([][]protocol.Op, error) {
	return ChunkOps(ops, maxCommandBytes)
}

func opName(op protocol.Op) string {
	if op == nil {
		return "<nil>"
	}
	return op.OpName()
}
