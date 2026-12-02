package rcon

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func testClient(conn net.Conn) *Client {
	return &Client{conn: conn, timeout: 2 * time.Second, maxPacketLen: DefaultMaxPacketLen, nextID: 1}
}

func TestAuthenticateAndExecute(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	done := make(chan error, 1)
	go func() {
		defer serverConn.Close()

		auth, err := readPacket(serverConn, DefaultMaxPacketLen)
		if err != nil {
			done <- err
			return
		}
		if auth.typ != typeAuth || auth.body != "secret" {
			done <- fmt.Errorf("auth packet = type %d body %q", auth.typ, auth.body)
			return
		}
		// Exercise the optional empty RESPONSE_VALUE some servers send first.
		if err := writePacket(serverConn, auth.id, typeResponseValue, ""); err != nil {
			done <- err
			return
		}
		if err := writePacket(serverConn, auth.id, typeAuthResponse, ""); err != nil {
			done <- err
			return
		}

		exec, err := readPacket(serverConn, DefaultMaxPacketLen)
		if err != nil {
			done <- err
			return
		}
		if exec.typ != typeExecCommand || exec.body != "/kt-hello" {
			done <- fmt.Errorf("exec packet = type %d body %q", exec.typ, exec.body)
			return
		}
		done <- writePacket(serverConn, exec.id, typeResponseValue, `{"protocol_version":"1.0"}`)
	}()

	client := testClient(clientConn)
	if err := client.authenticate("secret"); err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	body, err := client.Execute("/kt-hello")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if body != `{"protocol_version":"1.0"}` {
		t.Fatalf("body = %q", body)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAuthenticateFailure(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	done := make(chan error, 1)
	go func() {
		defer serverConn.Close()
		auth, err := readPacket(serverConn, DefaultMaxPacketLen)
		if err != nil {
			done <- err
			return
		}
		_ = auth
		done <- writePacket(serverConn, -1, typeAuthResponse, "")
	}()

	err := testClient(clientConn).authenticate("wrong")
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("authenticate error = %v, want ErrAuth", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestReadPacketRejectsBadPadding(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	go func() {
		defer serverConn.Close()
		// length 10, id 1, type 0, then two non-NUL padding bytes
		_, _ = serverConn.Write([]byte{10, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 'x', 'y'})
	}()

	if _, err := readPacket(clientConn, DefaultMaxPacketLen); !errors.Is(err, ErrProtocol) {
		t.Fatalf("readPacket error = %v, want ErrProtocol", err)
	}
}

func TestReadPacketAcceptsLargeBody(t *testing.T) {
	body := strings.Repeat("x", 64*1024)
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	go func() {
		defer serverConn.Close()
		_ = writePacket(serverConn, 1, typeResponseValue, body)
	}()

	p, err := readPacket(clientConn, DefaultMaxPacketLen)
	if err != nil {
		t.Fatalf("readPacket with %d-byte body: %v", len(body), err)
	}
	if p.body != body {
		t.Fatalf("body length = %d, want %d", len(p.body), len(body))
	}
}

func TestReadPacketHonorsConfiguredLimit(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	go func() {
		defer serverConn.Close()
		_ = writePacket(serverConn, 1, typeResponseValue, strings.Repeat("x", 2048))
	}()

	if _, err := readPacket(clientConn, 1024); !errors.Is(err, ErrProtocol) {
		t.Fatalf("readPacket error = %v, want ErrProtocol", err)
	}
}
