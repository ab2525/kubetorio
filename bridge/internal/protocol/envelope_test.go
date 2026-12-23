package protocol

import (
	"compress/flate"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sampleEnvelope = `{"v":1,"seq":1042,"ops":[{"op":"ctx.state","ctx":"kind-a","connected":true,"server_version":"v1.31.0","mode":"read-write"},{"op":"ent.upsert","ctx":"kind-a","key":"pod/abc-123","proto":"kt-pod","pos":{"x":12.5,"y":-3.25},"dir":4,"label":"api-7d9f","status":"running","badges":["ready","2/2"],"tags":{"namespace":"demo"}}]}`

func TestEnvelopeMarshalMatchesSpikeSample(t *testing.T) {
	envelope := NewEnvelope(1042,
		CtxState{Ctx: "kind-a", Connected: true, ServerVersion: "v1.31.0", Mode: "read-write"},
		EntUpsert{
			Ctx: "kind-a", Key: "pod/abc-123", Proto: "kt-pod",
			Pos: Position{X: 12.5, Y: -3.25}, Dir: 4, Label: "api-7d9f",
			Status: "running", Badges: []string{"ready", "2/2"},
			Tags: map[string]string{"namespace": "demo"},
		},
	)
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(raw) != sampleEnvelope {
		t.Fatalf("envelope JSON mismatch\n got: %s\nwant: %s", raw, sampleEnvelope)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	ops := []Op{
		SurfaceEnsure{Ctx: "kind-a", Label: "Kind A"},
		CtxState{Ctx: "kind-a", Connected: true, ServerVersion: "v1.31.0", Mode: "operate"},
		ZoneUpsert{
			Ctx: "kind-a", ID: "ns/demo", Kind: "namespace",
			Rect: Rect{X: 1, Y: 2, W: 64, H: 64}, Label: "demo",
			Tint: Tint{R: 0.1, G: 0.2, B: 0.3, A: 1}, Flags: []string{"border", "tag"},
			Caption: "DEMO 3", CaptionSize: 6,
		},
		ZoneRemove{Ctx: "kind-a", ID: "ns/old"},
		EntUpsert{
			Ctx: "kind-a", Key: "pod/abc-123", Proto: "kt-pod",
			Pos: Position{X: 12.5, Y: -3.25}, Dir: 4, Label: "api-7d9f",
			Status: "running", Badges: []string{"ready", "2/2"},
			Tags: map[string]string{"namespace": "demo"},
		},
		EntStatus{Ctx: "kind-a", Key: "pod/abc-123", Status: "pending", Badges: []string{"waiting"}},
		EntRemove{Ctx: "kind-a", Key: "pod/abc-123", Effect: "explosion"},
		BeltLoad{Ctx: "kind-a", Key: "belt/feed", Items: []string{"iron-plate"}},
		LinkUpsert{Ctx: "kind-a", ID: "link-1", From: "pod/a", To: "service/b", Style: "belt"},
		LinkRemove{Ctx: "kind-a", ID: "link-1"},
		Alert{Ctx: "kind-a", Key: "pod/a", Severity: "warning", Text: "BackOff", TTL: 60},
		IntentResult{ID: "intent-1", State: "CONFIRMED", Reason: "deleted"},
		GUIData{ReqID: "req-1", Player: "alice", Payload: map[string]any{"lines": []any{"a", "b"}}},
		ResyncBegin{Ctx: "kind-a", Generation: 7},
		ResyncEnd{Ctx: "kind-a", Generation: 7},
	}
	encoded, err := Encode(NewEnvelope(1042, ops...))
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if strings.ContainsAny(encoded, "\r\n") {
		t.Fatalf("encoded payload contains whitespace: %q", encoded)
	}

	decoded, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if decoded.V != EnvelopeVersion || decoded.Seq != 1042 {
		t.Fatalf("decoded header = v%d seq%d", decoded.V, decoded.Seq)
	}
	if !reflect.DeepEqual(decoded.Ops, ops) {
		t.Fatalf("ops mismatch\n got: %#v\nwant: %#v", decoded.Ops, ops)
	}
}

func TestEncodingIsZlibThenPaddedBase64(t *testing.T) {
	envelope := NewEnvelope(1042, CtxState{Ctx: "kind-a", Connected: true})
	payload, err := Encode(envelope)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	compressed, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("not standard padded base64: %v", err)
	}
	zr, err := zlib.NewReader(strings.NewReader(string(compressed)))
	if err != nil {
		t.Fatalf("not a zlib stream: %v", err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("inflate: %v", err)
	}
	if err := zr.Close(); err != nil {
		t.Fatalf("close zlib: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("inflated bytes are not JSON: %q", raw)
	}
	var decoded Envelope
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal inflated envelope: %v", err)
	}
	if decoded.Seq != 1042 {
		t.Fatalf("seq = %d", decoded.Seq)
	}
}

func TestDecodeRejectsRawDeflate(t *testing.T) {
	raw := []byte(sampleEnvelope)
	var buf strings.Builder
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	payload := base64.StdEncoding.EncodeToString([]byte(buf.String()))
	if _, err := Decode(payload); err == nil {
		t.Fatal("raw DEFLATE accepted; helpers.decode_string requires zlib")
	}
}

func TestDecodeRejectsBadEncoding(t *testing.T) {
	cases := map[string]string{
		"base64": "!!not base64!!",
		"zlib":   base64.StdEncoding.EncodeToString([]byte("not zlib")),
		"json":   mustCompress(t, []byte("not json")),
	}
	for name, payload := range cases {
		if _, err := Decode(payload); err == nil {
			t.Errorf("%s: invalid payload accepted", name)
		}
	}
}

func TestDecodeRejectsVersionMismatch(t *testing.T) {
	payload := mustCompress(t, []byte(`{"v":2,"seq":1,"ops":[]}`))
	_, err := Decode(payload)
	if !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("error = %v, want ErrVersionMismatch", err)
	}
}

func TestDecodeRejectsMissingVersion(t *testing.T) {
	payload := mustCompress(t, []byte(`{"seq":1,"ops":[]}`))
	_, err := Decode(payload)
	if !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("error = %v, want ErrInvalidEnvelope", err)
	}
}

func TestDecodeRejectsUnknownOp(t *testing.T) {
	payload := mustCompress(t, []byte(`{"v":1,"seq":1,"ops":[{"op":"future.op"}]}`))
	_, err := Decode(payload)
	if !errors.Is(err, ErrUnknownOp) {
		t.Fatalf("error = %v, want ErrUnknownOp", err)
	}
}

func TestEncodeRejectsWrongVersion(t *testing.T) {
	if _, err := Encode(Envelope{V: 2, Seq: 1}); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("error = %v, want ErrVersionMismatch", err)
	}
}

func TestEmptyOpsEncodeAsArray(t *testing.T) {
	raw, err := json.Marshal(NewEnvelope(3))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"v":1,"seq":3,"ops":[]}` {
		t.Fatalf("empty envelope = %s", raw)
	}
}

func TestEventsRoundTrip(t *testing.T) {
	events := []Event{
		Intent{
			ID: "intent-1", Player: "alice", Ctx: "kind-a", Action: "delete-pod",
			Targets: []string{"pod/abc-123"}, Params: map[string]any{"grace": "30"},
		},
		GUIRequest{ReqID: "req-1", Player: "alice", Ctx: "kind-a", Key: "pod/abc-123", What: "logs"},
		PlayerJoin{Player: "alice"},
		PlayerLeave{Player: "alice"},
	}
	encoded, err := EncodeEvents(events)
	if err != nil {
		t.Fatalf("EncodeEvents: %v", err)
	}
	decoded, err := DecodeEvents(encoded)
	if err != nil {
		t.Fatalf("DecodeEvents: %v", err)
	}
	if !reflect.DeepEqual(decoded, events) {
		t.Fatalf("events mismatch\n got: %#v\nwant: %#v", decoded, events)
	}

	// /kt-poll may return a plain JSON array, with rcon.print's newline.
	plain, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err = DecodeEvents(string(plain) + "\n")
	if err != nil {
		t.Fatalf("DecodeEvents plain: %v", err)
	}
	if !reflect.DeepEqual(decoded, events) {
		t.Fatalf("plain events mismatch\n got: %#v\nwant: %#v", decoded, events)
	}

	wrapped := `{"events":` + string(plain) + `}`
	decoded, err = DecodeEvents(wrapped)
	if err != nil {
		t.Fatalf("DecodeEvents wrapped: %v", err)
	}
	if len(decoded) != len(events) {
		t.Fatalf("wrapped event count = %d", len(decoded))
	}
}

func TestDecodeEventsRejectsUnknownAndEmpty(t *testing.T) {
	if _, err := DecodeEvents(`[{"event":"future.event"}]`); !errors.Is(err, ErrUnknownEvent) {
		t.Fatalf("unknown event error = %v", err)
	}
	if _, err := DecodeEvents("  \n"); err == nil {
		t.Fatal("empty event batch accepted")
	}
}

func TestParseApplyReply(t *testing.T) {
	reply, err := ParseApplyReply("{\"seq\":1042,\"applied\":1,\"errors\":[{\"op\":2,\"message\":\"unknown op\"}]}\n")
	if err != nil {
		t.Fatalf("ParseApplyReply: %v", err)
	}
	if reply.Seq != 1042 || reply.Applied != 1 {
		t.Fatalf("reply = %+v", reply)
	}
	if reply.OK() || len(reply.Errors) != 1 || reply.Errors[0].Op != 2 || reply.Errors[0].Message != "unknown op" {
		t.Fatalf("reply errors = %+v", reply.Errors)
	}

	ok, err := ParseApplyReply(`{"seq":7,"applied":3,"errors":[]}`)
	if err != nil {
		t.Fatalf("ParseApplyReply ok: %v", err)
	}
	if !ok.OK() || ok.Errors == nil {
		t.Fatalf("empty errors should be OK and non-nil: %+v", ok)
	}

	if _, err := ParseApplyReply(`not json`); err == nil {
		t.Fatal("invalid apply reply accepted")
	}
}

func TestOpAndEventCataloguesCoverSpec(t *testing.T) {
	ops := OpSpecs()
	if len(ops) != len(opRegistrations) {
		t.Fatalf("OpSpecs length = %d, want %d", len(ops), len(opRegistrations))
	}
	for _, op := range ops {
		if op.Name == "" || op.Description == "" || len(op.Fields) == 0 {
			t.Errorf("incomplete op spec: %+v", op)
		}
		for _, field := range op.Fields {
			if field.Name == "" || field.Type == "" {
				t.Errorf("incomplete field in %s: %+v", op.Name, field)
			}
		}
	}
	if got := len(EventSpecs()); got != 4 {
		t.Fatalf("EventSpecs length = %d, want 4", got)
	}
}

func TestProtocolDocIsUpToDate(t *testing.T) {
	path := filepath.Join("..", "..", "..", "docs", "PROTOCOL.md")
	committed, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (run make protocol-docs)", path, err)
	}
	if string(committed) != Markdown() {
		t.Fatalf("%s is stale; run make protocol-docs", path)
	}
}

func mustCompress(t *testing.T, raw []byte) string {
	t.Helper()
	payload, err := compressBytes(raw)
	if err != nil {
		t.Fatalf("compress: %v", err)
	}
	return payload
}
