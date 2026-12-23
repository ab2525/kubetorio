package headless

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

// TestHeadlessRAD55ZoneCaption covers the optional zone caption: none, add,
// change in place, shorten, clear and remove with the zone.
func TestHeadlessRAD55ZoneCaption(t *testing.T) {
	if testing.Short() {
		t.Skip("headless integration test skipped in short mode")
	}
	if os.Getenv("KUBETORIO_FACTORIO_IMAGE") == "" {
		t.Skip("set KUBETORIO_FACTORIO_IMAGE to run the headless integration test")
	}

	root := repositoryRoot()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	server, err := Start(ctx, Options{
		ModZip:         filepath.Join(root, "dist", "kubetorio_"+modVersion(t, root)+".zip"),
		StartupTimeout: 90 * time.Second,
	})
	if err != nil {
		t.Fatalf("start headless server: %v", err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("headless server logs:\n%s", server.Logs())
		}
		_ = server.Close()
	})

	const kubeContext = "caption-test"
	texts := func() int {
		t.Helper()
		out, err := server.Execute(`/silent-command local n = 0 for _, o in pairs(rendering.get_all_objects("kubetorio")) do ` +
			`if o.type == "text" then n = n + 1 end end rcon.print(n)`)
		if err != nil {
			t.Fatalf("count text objects: %v", err)
		}
		n, err := strconv.Atoi(strings.TrimSpace(out))
		if err != nil {
			t.Fatalf("count text objects: %q", out)
		}
		return n
	}
	// The first Lua command only answers with the achievements warning.
	_, _ = server.Execute("/silent-command rcon.print(1)")

	zone := protocol.ZoneUpsert{
		Ctx: kubeContext, ID: "station/build", Kind: "station",
		Rect: protocol.Rect{X: 64, Y: 32, W: 32, H: 24}, Label: "Build",
		Tint: protocol.Tint{R: 0.2, G: 0.6, B: 0.9, A: 1},
	}
	seq := uint64(0)
	upsert := func() oracle.Zone {
		t.Helper()
		seq++
		kub38AssertApply(t, kub38ApplyOps(t, server, seq, zone), seq, 1)
		return kub38DumpSnapshot(t, server, kubeContext).Zones[zone.ID]
	}
	assertCaption := func(got oracle.Zone, text string, size float64) {
		t.Helper()
		if got.Caption == nil || !got.Caption.Valid || got.Caption.Text != text || got.Caption.Size != size {
			t.Fatalf("caption = %+v, want %q at size %g", got.Caption, text, size)
		}
		if want := (oracle.Position{X: 80, Y: 31}); got.Caption.Target == nil || *got.Caption.Target != want {
			t.Fatalf("caption target = %+v, want %+v", got.Caption.Target, want)
		}
	}

	// Without a caption the zone draws only what it always did.
	plain := upsert()
	if plain.Caption != nil {
		t.Fatalf("zone without a caption has one: %+v", plain.Caption)
	}
	before := texts()

	// Add, at the default size. The nameplate is untouched.
	zone.Caption = "BUILD 3"
	added := upsert()
	assertCaption(added, "BUILD 3", 5)
	if got := texts(); got != before+1 {
		t.Fatalf("text objects = %d, want %d", got, before+1)
	}
	if added.Nameplate.RenderID != plain.Nameplate.RenderID || added.Nameplate.Text != "Build" {
		t.Fatalf("caption changed the nameplate: %+v, was %+v", added.Nameplate, plain.Nameplate)
	}

	// Change text and size in place: same render object.
	zone.Caption, zone.CaptionSize = "BUILD 4", 4
	changed := upsert()
	assertCaption(changed, "BUILD 4", 4)
	if changed.Caption.RenderID != added.Caption.RenderID {
		t.Fatalf("caption was redrawn: id %d, was %d", changed.Caption.RenderID, added.Caption.RenderID)
	}

	// Long captions are cut to the zone's 32 tiles. At size 5 a character
	// counts 1.55 tiles, or 2.2 when wide or not ASCII, as is the ellipsis.
	zone.CaptionSize = 5
	for caption, want := range map[string]string{
		strings.Repeat("A", 20): strings.Repeat("A", 20), // 31 tiles: fits
		strings.Repeat("A", 21): strings.Repeat("A", 19) + "…",
		strings.Repeat("W", 40): strings.Repeat("W", 13) + "…",
		strings.Repeat("é", 40): strings.Repeat("é", 13) + "…",
	} {
		zone.Caption = caption
		assertCaption(upsert(), want, 5)
	}

	// With no room for a character beside it, the ellipsis stands alone.
	zone.Caption, zone.CaptionSize = "ABC", 50
	assertCaption(upsert(), "…", 50)

	// A bad size is reported and leaves the caption alone.
	for _, size := range []any{-1, 0, false, "big"} {
		seq++
		bad := kub38ZoneMap(kubeContext, zone.ID, "Build", 64, 32, 32, 24)
		bad["caption"], bad["caption_size"] = "BAD", size
		reply := kub38ExecuteApply(t, server, kub38RawEnvelope(t, 1, seq, []map[string]any{bad}))
		if reply.Applied != 0 || len(reply.Errors) != 1 || !strings.Contains(reply.Errors[0].Message, "caption_size") {
			t.Fatalf("caption_size %v reply = %+v", size, reply)
		}
	}
	assertCaption(kub38DumpSnapshot(t, server, kubeContext).Zones[zone.ID], "…", 50)
	if got := texts(); got != before+1 {
		t.Fatalf("text objects after a bad size = %d, want %d", got, before+1)
	}

	// Dropping the caption removes only the caption.
	zone.Caption, zone.CaptionSize = "", 0
	if cleared := upsert(); cleared.Caption != nil || !cleared.Nameplate.Valid {
		t.Fatalf("cleared zone: caption %+v, nameplate %+v", cleared.Caption, cleared.Nameplate)
	}
	if got := texts(); got != before {
		t.Fatalf("text objects after clearing = %d, want %d", got, before)
	}

	// Removing the zone removes the caption with it, leaving no text behind:
	// one fewer than the bare zone, whose nameplate goes too.
	zone.Caption = "BUILD 5"
	assertCaption(upsert(), "BUILD 5", 5)
	seq++
	kub38AssertApply(t, kub38ApplyOps(t, server, seq, protocol.ZoneRemove{Ctx: kubeContext, ID: zone.ID}), seq, 1)
	if got := texts(); got != before-1 {
		t.Fatalf("text objects after zone.remove = %d, want %d", got, before-1)
	}
}
