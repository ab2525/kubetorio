package headless

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/fixture"
	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
	"gopkg.in/yaml.v3"
)

func TestHeadlessKUB42RenderFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("headless integration test skipped in short mode")
	}
	if os.Getenv("KUBETORIO_FACTORIO_IMAGE") == "" {
		t.Skip("set KUBETORIO_FACTORIO_IMAGE to run the headless integration test")
	}

	root := repositoryRoot()
	fixturePath := filepath.Join(root, "test", "fixtures", "three-district.yaml")
	world, err := fixture.Load(fixturePath)
	if err != nil {
		t.Fatalf("load fixture: %v", err)
	}
	expected, err := world.ExpectedSnapshot()
	if err != nil {
		t.Fatalf("expected snapshot: %v", err)
	}
	binary := kub42BridgeBinary(t, root)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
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

	// Round trip: the dump must contain exactly the fixture's keyed records.
	kub42RunBridge(t, ctx, binary, fixturePath, server.Addr, 0)
	first := kub42Dump(t, server, world.Ctx)
	if err := oracle.Compare(first, expected); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if len(first.Zones) != len(world.Zones) || len(first.Entities) != len(world.Entities) ||
		len(first.Links) != len(world.Links) {
		t.Fatalf("round trip counts = zones:%d entities:%d links:%d",
			len(first.Zones), len(first.Entities), len(first.Links))
	}
	if first.Surface == nil || !first.Surface.Exists || first.Surface.Label != world.Label {
		t.Fatalf("round trip surface = %+v, want label %q", first.Surface, world.Label)
	}

	// Idempotency: the second identical push must leave the complete oracle
	// state untouched, not just the keyed records.
	kub42RunBridge(t, ctx, binary, fixturePath, server.Addr, 0)
	second := kub42Dump(t, server, world.Ctx)
	if !reflect.DeepEqual(second, first) {
		t.Fatalf("second push changed the dump\nfirst:  %+v\nsecond: %+v", first, second)
	}

	// Kill the bridge after the server has applied the first envelope but
	// before the bridge receives its reply. The restart then proves the
	// at-least-once push converges from a partially applied world. Use a
	// fresh context so the earlier full pushes cannot satisfy the check.
	killFixturePath, killExpected := kub42WriteWorld(t, world, world.Ctx+"-kill")
	killOps, err := fixture.Load(killFixturePath)
	if err != nil {
		t.Fatalf("load kill fixture: %v", err)
	}
	ops, err := killOps.Ops()
	if err != nil {
		t.Fatalf("Ops: %v", err)
	}
	limit := kub42SplitLimit(t, ops)
	proxy := startKub42BarrierProxy(t, server)
	cmd := exec.CommandContext(ctx, binary,
		"render-fixture",
		"--fixture", killFixturePath,
		"--rcon-addr", proxy.addr,
		"--rcon-password", "kubetorio",
		"--max-command-bytes", strconv.Itoa(limit),
	)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		proxy.Close()
		t.Fatalf("start render-fixture: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	select {
	case <-proxy.barrier:
	case err := <-proxy.errCh:
		_ = cmd.Process.Kill()
		<-waitCh
		proxy.Close()
		t.Fatalf("barrier proxy: %v", err)
	case err := <-waitCh:
		proxy.Close()
		t.Fatalf("render-fixture exited before the first envelope was held: %v\n%s", err, output.String())
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		<-waitCh
		proxy.Close()
		t.Fatalf("timed out waiting for the first envelope\n%s", output.String())
	}

	if err := cmd.Process.Kill(); err != nil {
		proxy.Close()
		t.Fatalf("kill render-fixture: %v", err)
	}
	<-waitCh
	proxy.Close()

	partial := kub42Dump(t, server, killExpected.Ctx)
	if len(partial.Entities) == len(killExpected.Entities) &&
		len(partial.Zones) == len(killExpected.Zones) &&
		len(partial.Links) == len(killExpected.Links) {
		t.Fatalf("first envelope contained the whole fixture: zones=%d entities=%d links=%d",
			len(partial.Zones), len(partial.Entities), len(partial.Links))
	}

	kub42RunBridge(t, ctx, binary, killFixturePath, server.Addr, 0)
	converged := kub42Dump(t, server, killExpected.Ctx)
	if err := oracle.Compare(converged, killExpected); err != nil {
		t.Fatalf("restarted push did not converge: %v", err)
	}
	if len(converged.Entities) != len(killExpected.Entities) ||
		len(converged.Zones) != len(killExpected.Zones) ||
		len(converged.Links) != len(killExpected.Links) {
		t.Fatalf("converged counts = zones:%d entities:%d links:%d",
			len(converged.Zones), len(converged.Entities), len(converged.Links))
	}
}

func kub42WriteWorld(t *testing.T, world fixture.World, ctx string) (string, oracle.Snapshot) {
	t.Helper()
	world.Ctx = ctx
	world.Label += " Kill/Restart"
	world.Zones = append([]protocol.ZoneUpsert(nil), world.Zones...)
	world.Entities = append([]protocol.EntUpsert(nil), world.Entities...)
	world.Links = append([]protocol.LinkUpsert(nil), world.Links...)
	for i := range world.Zones {
		world.Zones[i].Ctx = ""
	}
	for i := range world.Entities {
		world.Entities[i].Ctx = ""
	}
	for i := range world.Links {
		world.Links[i].Ctx = ""
	}
	expected, err := world.ExpectedSnapshot()
	if err != nil {
		t.Fatalf("kill fixture snapshot: %v", err)
	}
	raw, err := yaml.Marshal(world)
	if err != nil {
		t.Fatalf("marshal kill fixture: %v", err)
	}
	path := filepath.Join(t.TempDir(), "kill-fixture.yaml")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write kill fixture: %v", err)
	}
	return path, expected
}

func kub42RunBridge(t *testing.T, ctx context.Context, binary, fixturePath, addr string, maxCommandBytes int) {
	t.Helper()
	args := []string{
		"render-fixture",
		"--fixture", fixturePath,
		"--rcon-addr", addr,
		"--rcon-password", "kubetorio",
	}
	if maxCommandBytes > 0 {
		args = append(args, "--max-command-bytes", strconv.Itoa(maxCommandBytes))
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("render-fixture: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "applied "+fixturePath) {
		t.Fatalf("render-fixture output = %q", output)
	}
}

func kub42Dump(t *testing.T, server *Server, kubeContext string) oracle.Snapshot {
	t.Helper()
	snapshot, err := server.Dump(kubeContext)
	if err != nil {
		t.Fatalf("dump %s: %v", kubeContext, err)
	}
	return snapshot
}

// kub42SplitLimit finds a command budget that fits every op on its own and
// splits the fixture across at least two envelopes, so killing after the
// first envelope really does leave part of the world unapplied.
func kub42SplitLimit(t *testing.T, ops []protocol.Op) int {
	t.Helper()
	limit := 0
	for _, op := range ops {
		commands, err := rcon.EncodeApplyCommands(1, []protocol.Op{op}, rcon.DefaultMaxCommandBytes)
		if err != nil {
			t.Fatalf("encode single %s: %v", op.OpName(), err)
		}
		if len(commands) != 1 {
			t.Fatalf("single %s produced %d commands", op.OpName(), len(commands))
		}
		if len(commands[0].Payload) > limit {
			limit = len(commands[0].Payload)
		}
	}
	commands, err := rcon.EncodeApplyCommands(1, ops, limit)
	if err != nil {
		t.Fatalf("encode fixture with limit %d: %v", limit, err)
	}
	if len(commands) < 2 {
		t.Fatalf("limit %d produced one command for the whole fixture", limit)
	}
	t.Logf("kill-test envelope limit %d splits fixture into %d commands", limit, len(commands))
	return limit
}

func kub42BridgeBinary(t *testing.T, root string) string {
	t.Helper()
	binary := filepath.Join(root, "bridge", "bin", "kubetorio")
	if _, err := os.Stat(binary); err == nil {
		return binary
	}

	binary = filepath.Join(t.TempDir(), "kubetorio")
	cmd := exec.Command("go", "build", "-o", binary, "./cmd/kubetorio")
	cmd.Dir = filepath.Join(root, "bridge")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build bridge: %v\n%s", err, output)
	}
	return binary
}

// kub42BarrierProxy is a minimal Source RCON server. It forwards commands to
// the real headless server, then holds the reply to the first /kt-apply so
// the test can kill the bridge with exactly one envelope applied.
type kub42BarrierProxy struct {
	addr     string
	listener net.Listener
	barrier  chan struct{}
	release  chan struct{}
	errCh    chan error
	done     chan struct{}
	once     sync.Once
	mu       sync.Mutex
	conn     net.Conn
}

func startKub42BarrierProxy(t *testing.T, server *Server) *kub42BarrierProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("barrier listen: %v", err)
	}
	proxy := &kub42BarrierProxy{
		addr:     listener.Addr().String(),
		listener: listener,
		barrier:  make(chan struct{}),
		release:  make(chan struct{}),
		errCh:    make(chan error, 1),
		done:     make(chan struct{}),
	}
	go proxy.serve(server)
	return proxy
}

func (p *kub42BarrierProxy) serve(server *Server) {
	defer close(p.done)
	conn, err := p.listener.Accept()
	if err != nil {
		p.report(err)
		return
	}
	defer conn.Close()
	p.mu.Lock()
	p.conn = conn
	p.mu.Unlock()

	auth, err := kub42ReadPacket(conn)
	if err != nil {
		p.report(fmt.Errorf("read auth: %w", err))
		return
	}
	if auth.typ != 3 {
		p.report(fmt.Errorf("packet type = %d, want auth", auth.typ))
		return
	}
	if err := kub42WritePacket(conn, auth.id, 2, ""); err != nil {
		p.report(fmt.Errorf("write auth response: %w", err))
		return
	}

	for {
		packet, err := kub42ReadPacket(conn)
		if err != nil {
			p.report(fmt.Errorf("read command: %w", err))
			return
		}
		if packet.typ != 2 {
			continue
		}
		raw, err := server.Execute(packet.body)
		if err != nil {
			p.report(fmt.Errorf("execute %q: %w", packet.body, err))
			return
		}
		if strings.HasPrefix(packet.body, "/kt-apply ") {
			close(p.barrier)
			<-p.release
			return
		}
		if err := kub42WritePacket(conn, packet.id, 0, raw); err != nil {
			p.report(fmt.Errorf("write command response: %w", err))
			return
		}
	}
}

func (p *kub42BarrierProxy) report(err error) {
	select {
	case p.errCh <- err:
	default:
	}
}

func (p *kub42BarrierProxy) Close() {
	p.once.Do(func() {
		close(p.release)
		_ = p.listener.Close()
		p.mu.Lock()
		if p.conn != nil {
			_ = p.conn.Close()
		}
		p.mu.Unlock()
	})
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
	}
}

type kub42Packet struct {
	id   int32
	typ  int32
	body string
}

func kub42ReadPacket(r io.Reader) (kub42Packet, error) {
	var length int32
	if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
		return kub42Packet{}, err
	}
	if length < 10 || length > 1024*1024+10 {
		return kub42Packet{}, fmt.Errorf("packet length %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return kub42Packet{}, err
	}
	return kub42Packet{
		id:   int32(binary.LittleEndian.Uint32(payload[0:4])),
		typ:  int32(binary.LittleEndian.Uint32(payload[4:8])),
		body: string(payload[8 : len(payload)-2]),
	}, nil
}

func kub42WritePacket(w io.Writer, id, typ int32, body string) error {
	length := int32(4 + 4 + len(body) + 2)
	if err := binary.Write(w, binary.LittleEndian, length); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, id); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, typ); err != nil {
		return err
	}
	if _, err := io.WriteString(w, body); err != nil {
		return err
	}
	_, err := w.Write([]byte{0, 0})
	return err
}
