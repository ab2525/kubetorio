package rcon

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

func testOp(label string) protocol.EntUpsert {
	return protocol.EntUpsert{
		Ctx: "kind-a", Key: "pod/" + label, Proto: "kt-pod",
		Pos: protocol.Position{X: 1, Y: 2}, Dir: 4, Label: label,
		Status: "running", Badges: []string{"ready"},
		Tags: map[string]string{"namespace": "demo"},
	}
}

func TestEncodeApplyCommandsEmpty(t *testing.T) {
	commands, err := EncodeApplyCommands(1, nil, 0)
	if err != nil {
		t.Fatalf("EncodeApplyCommands: %v", err)
	}
	if len(commands) != 0 {
		t.Fatalf("commands = %d, want 0", len(commands))
	}
}

func TestEncodeApplyCommandsSingleFitsExactly(t *testing.T) {
	op := testOp("a")
	probe, err := protocol.Encode(protocol.Envelope{V: protocol.EnvelopeVersion, Seq: 1, Ops: []protocol.Op{op}})
	if err != nil {
		t.Fatal(err)
	}

	commands, err := EncodeApplyCommands(1, []protocol.Op{op}, len(probe))
	if err != nil {
		t.Fatalf("EncodeApplyCommands exact fit: %v", err)
	}
	if len(commands) != 1 {
		t.Fatalf("commands = %d, want 1", len(commands))
	}
	if commands[0].Payload != probe || commands[0].Seq != 1 {
		t.Fatalf("unexpected command: %+v", commands[0])
	}
	if len(commands[0].Ops) != 1 {
		t.Fatalf("ops = %d, want 1", len(commands[0].Ops))
	}
}

func TestEncodeApplyCommandsRejectsOpOverLimit(t *testing.T) {
	op := testOp("a")
	probe, err := protocol.Encode(protocol.Envelope{V: protocol.EnvelopeVersion, Seq: 1, Ops: []protocol.Op{op}})
	if err != nil {
		t.Fatal(err)
	}

	_, err = EncodeApplyCommands(1, []protocol.Op{op}, len(probe)-1)
	if !errors.Is(err, ErrOpTooLarge) {
		t.Fatalf("error = %v, want ErrOpTooLarge", err)
	}

	huge := testOp("huge")
	huge.Label = randomString(4 * DefaultMaxCommandBytes)
	if _, err := EncodeApplyCommands(1, []protocol.Op{huge}, 0); !errors.Is(err, ErrOpTooLarge) {
		t.Fatalf("huge op error = %v, want ErrOpTooLarge", err)
	}
}

func TestEncodeApplyCommandsSplitsAtBoundary(t *testing.T) {
	first := protocol.CtxState{Ctx: "kind-a", Connected: true, ServerVersion: "v1.31.0", Mode: "operate"}
	second := testOp(randomString(500))
	firstProbe, err := protocol.Encode(protocol.Envelope{V: protocol.EnvelopeVersion, Seq: 1, Ops: []protocol.Op{first}})
	if err != nil {
		t.Fatal(err)
	}
	secondProbe, err := protocol.Encode(protocol.Envelope{V: protocol.EnvelopeVersion, Seq: 1, Ops: []protocol.Op{second}})
	if err != nil {
		t.Fatal(err)
	}
	if len(firstProbe) > len(secondProbe) {
		t.Fatalf("test setup: first op (%d) does not fit below second op's limit (%d)", len(firstProbe), len(secondProbe))
	}

	commands, err := EncodeApplyCommands(1, []protocol.Op{first, second}, len(secondProbe))
	if err != nil {
		t.Fatalf("EncodeApplyCommands: %v", err)
	}
	if len(commands) != 2 {
		t.Fatalf("commands = %d, want 2", len(commands))
	}
	for i, command := range commands {
		if len(command.Payload) > len(secondProbe) {
			t.Errorf("command %d payload = %d bytes, limit %d", i, len(command.Payload), len(secondProbe))
		}
		if command.Seq != uint64(i+1) {
			t.Errorf("command %d seq = %d, want %d", i, command.Seq, i+1)
		}
	}
	if commands[0].Ops[0].OpName() != protocol.OpCtxState || commands[1].Ops[0].OpName() != protocol.OpEntUpsert {
		t.Fatalf("op order not preserved: %+v", commands)
	}
}

func TestEncodeApplyCommandsManyOps(t *testing.T) {
	ops := make([]protocol.Op, 2000)
	for i := range ops {
		ops[i] = testOp(fmt.Sprintf("pod-%04d", i))
	}
	commands, err := EncodeApplyCommands(1042, ops, 0)
	if err != nil {
		t.Fatalf("EncodeApplyCommands: %v", err)
	}
	if len(commands) < 2 {
		t.Fatalf("commands = %d, want more than one", len(commands))
	}

	seen := 0
	for i, command := range commands {
		if len(command.Payload) > DefaultMaxCommandBytes {
			t.Errorf("command %d payload = %d, limit %d", i, len(command.Payload), DefaultMaxCommandBytes)
		}
		if command.Seq != 1042+uint64(i) {
			t.Errorf("command %d seq = %d", i, command.Seq)
		}
		for _, op := range command.Ops {
			want := fmt.Sprintf("pod-%04d", seen)
			if op.(protocol.EntUpsert).Label != want {
				t.Fatalf("op %d label = %q, want %q", seen, op.(protocol.EntUpsert).Label, want)
			}
			seen++
		}
	}
	if seen != len(ops) {
		t.Fatalf("saw %d ops, want %d", seen, len(ops))
	}
}

func TestChunkOpsAndChunkCommands(t *testing.T) {
	ops := []protocol.Op{
		testOp(randomString(200)),
		testOp(randomString(200)),
		testOp(randomString(200)),
	}
	// Derive the limit from the largest single op. Compressed sizes can
	// differ by a few bytes between Go zlib versions, so do not assume the
	// first op is the worst case.
	limit := 0
	for _, op := range ops {
		probe, err := protocol.Encode(protocol.Envelope{V: protocol.EnvelopeVersion, Seq: 0, Ops: []protocol.Op{op}})
		if err != nil {
			t.Fatal(err)
		}
		if len(probe) > limit {
			limit = len(probe)
		}
	}

	chunks, err := ChunkOps(ops, limit)
	if err != nil {
		t.Fatalf("ChunkOps: %v", err)
	}
	if len(chunks) != 3 {
		t.Fatalf("chunks = %d, want 3", len(chunks))
	}
	payloads, err := ChunkCommands(0, ops, limit)
	if err != nil {
		t.Fatalf("ChunkCommands: %v", err)
	}
	if len(payloads) != len(chunks) {
		t.Fatalf("payloads = %d, chunks = %d", len(payloads), len(chunks))
	}
	for i := range payloads {
		if len(payloads[i]) > limit {
			t.Errorf("payload %d = %d bytes, limit %d", i, len(payloads[i]), limit)
		}
	}
}

func TestDefaultMaxCommandBytesIsS1Value(t *testing.T) {
	if DefaultMaxCommandBytes != 3500 {
		t.Fatalf("DefaultMaxCommandBytes = %d, want 3500", DefaultMaxCommandBytes)
	}
}

// testServer is a minimal Factorio-like RCON peer for reconnect tests.
type testServer struct {
	listener net.Listener
	password string

	mu       sync.Mutex
	conns    map[net.Conn]struct{}
	commands []string
	closed   bool
}

func startTestServer(t *testing.T, addr, password string) *testServer {
	t.Helper()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &testServer{
		listener: listener,
		password: password,
		conns:    make(map[net.Conn]struct{}),
	}
	go s.acceptLoop()
	t.Cleanup(s.Close)
	return s
}

func (s *testServer) Addr() string { return s.listener.Addr().String() }

func (s *testServer) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	_ = s.listener.Close()
	for conn := range s.conns {
		_ = conn.Close()
	}
	s.mu.Unlock()
}

func (s *testServer) closeConnections() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for conn := range s.conns {
		_ = conn.Close()
	}
}

func (s *testServer) setPassword(password string) {
	s.mu.Lock()
	s.password = password
	s.mu.Unlock()
}

func (s *testServer) Password() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.password
}

func (s *testServer) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *testServer) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		go s.serve(conn)
	}
}

func (s *testServer) serve(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()

	for {
		p, err := readPacket(conn, DefaultMaxPacketLen)
		if err != nil {
			return
		}
		switch p.typ {
		case typeAuth:
			if p.body != s.Password() {
				_ = writePacket(conn, -1, typeAuthResponse, "")
				return
			}
			if err := writePacket(conn, p.id, typeAuthResponse, ""); err != nil {
				return
			}
		case typeExecCommand:
			s.mu.Lock()
			s.commands = append(s.commands, p.body)
			s.mu.Unlock()
			if err := writePacket(conn, p.id, typeResponseValue, `{"protocol_version":"1.0"}`); err != nil {
				return
			}
		}
	}
}

func TestDialerRetriesUntilServerAppears(t *testing.T) {
	server := startTestServer(t, "127.0.0.1:0", "not-the-password")
	go func() {
		time.Sleep(150 * time.Millisecond)
		server.setPassword("secret")
	}()

	dialer := Dialer{
		Addr:          server.Addr(),
		Password:      "secret",
		Options:       Options{Timeout: 200 * time.Millisecond},
		RetryInterval: 25 * time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	client, err := dialer.Dial(ctx)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()
	if _, err := client.Execute("/kt-hello"); err != nil {
		t.Fatalf("Execute: %v", err)
	}
}

func randomString(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	rng := rand.New(rand.NewSource(1))
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[rng.Intn(len(alphabet))]
	}
	return string(b)
}

func TestDialerReturnsContextError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	dialer := Dialer{
		Addr:          addr,
		Password:      "secret",
		Options:       Options{Timeout: 100 * time.Millisecond},
		RetryInterval: 10 * time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err = dialer.Dial(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline", err)
	}
}

func TestClientReconnect(t *testing.T) {
	server := startTestServer(t, "127.0.0.1:0", "secret")
	client, err := Dial(server.Addr(), "secret", Options{Timeout: time.Second})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	if _, err := client.Execute("/kt-hello"); err != nil {
		t.Fatalf("Execute before reconnect: %v", err)
	}
	server.closeConnections()
	time.Sleep(20 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.Reconnect(ctx); err != nil {
		t.Fatalf("Reconnect: %v", err)
	}
	if _, err := client.Execute("/kt-hello"); err != nil {
		t.Fatalf("Execute after reconnect: %v", err)
	}
	if got := len(server.Commands()); got != 2 {
		t.Fatalf("server saw %d commands, want 2", got)
	}
}

func TestClientReconnectWithoutAddress(t *testing.T) {
	client := &Client{}
	if err := client.Reconnect(context.Background()); !errors.Is(err, ErrNoAddress) {
		t.Fatalf("error = %v, want ErrNoAddress", err)
	}
}
