// Package rcon implements the small subset of the Source RCON protocol used
// by the Factorio headless server: authenticate, execute commands, reconnect,
// and split protocol envelopes into bounded commands.
package rcon

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

const (
	typeResponseValue = int32(0)
	typeExecCommand   = int32(2)
	typeAuthResponse  = int32(2)
	typeAuth          = int32(3)

	// Packet length excludes the 4-byte length field itself.
	headerSize   = 8
	paddingSize  = 2
	minPacketLen = headerSize + paddingSize

	// DefaultMaxPacketLen allows a 1 MiB body plus framing. The old 4096-byte
	// cap is too small for paged world dumps; S1 will measure real limits.
	DefaultMaxPacketLen int32 = 1024*1024 + headerSize + paddingSize

	// DefaultMaxCommandBytes is the S1 policy for an encoded /kt-apply
	// payload.
	DefaultMaxCommandBytes = protocol.DefaultMaxCommandBytes

	// DefaultRetryInterval is used by Dialer and Client.Reconnect.
	DefaultRetryInterval = 2 * time.Second
)

// Options configures a Client. Zero values use defaults.
type Options struct {
	Timeout       time.Duration
	MaxPacketLen  int32
	RetryInterval time.Duration
}

func (o Options) withDefaults() Options {
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Second
	}
	if o.MaxPacketLen <= 0 {
		o.MaxPacketLen = DefaultMaxPacketLen
	}
	if o.RetryInterval <= 0 {
		o.RetryInterval = DefaultRetryInterval
	}
	return o
}

var (
	// ErrAuth means the server rejected the RCON password.
	ErrAuth = errors.New("rcon: authentication failed")
	// ErrProtocol means the server sent a malformed or unexpected packet.
	ErrProtocol = errors.New("rcon: protocol error")
	// ErrNoAddress means a Client was not created by Dial and has no address
	// to reconnect to.
	ErrNoAddress = errors.New("rcon: no dial address")
)

type packet struct {
	id   int32
	typ  int32
	body string
}

// Client is an authenticated RCON connection.
type Client struct {
	conn          net.Conn
	addr          string
	password      string
	timeout       time.Duration
	maxPacketLen  int32
	retryInterval time.Duration
	nextID        int32
}

// Dial connects to the RCON server and authenticates with password.
func Dial(addr, password string, opts Options) (*Client, error) {
	opts = opts.withDefaults()
	conn, err := net.DialTimeout("tcp", addr, opts.Timeout)
	if err != nil {
		return nil, err
	}
	c := &Client{
		conn:          conn,
		addr:          addr,
		password:      password,
		timeout:       opts.Timeout,
		maxPacketLen:  opts.MaxPacketLen,
		retryInterval: opts.RetryInterval,
		nextID:        1,
	}
	if err := c.authenticate(password); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return c, nil
}

// Execute runs one console command and returns its response body.
func (c *Client) Execute(command string) (string, error) {
	if command == "" {
		return "", errors.New("rcon: empty command")
	}
	id := c.takeID()
	if err := c.writePacket(id, typeExecCommand, command); err != nil {
		return "", err
	}
	for {
		p, err := c.readPacket()
		if err != nil {
			return "", err
		}
		if p.id == -1 {
			return "", ErrAuth
		}
		if p.id != id {
			continue // response to an earlier request
		}
		if p.typ != typeResponseValue {
			return "", fmt.Errorf("%w: unexpected packet type %d", ErrProtocol, p.typ)
		}
		return p.body, nil
	}
}

// Close closes the underlying connection.
func (c *Client) Close() error {
	return c.conn.Close()
}

func (c *Client) takeID() int32 {
	id := c.nextID
	c.nextID++
	if c.nextID < 1 {
		c.nextID = 1
	}
	return id
}

func (c *Client) authenticate(password string) error {
	id := c.takeID()
	if err := c.writePacket(id, typeAuth, password); err != nil {
		return err
	}
	// Source RCON servers send an empty RESPONSE_VALUE before the auth
	// response; some, including Factorio, may send only the auth response.
	for i := 0; i < 2; i++ {
		p, err := c.readPacket()
		if err != nil {
			return err
		}
		switch p.typ {
		case typeResponseValue:
			continue
		case typeAuthResponse:
			if p.id == -1 {
				return ErrAuth
			}
			if p.id != id {
				return fmt.Errorf("%w: auth response id %d", ErrProtocol, p.id)
			}
			return nil
		default:
			return fmt.Errorf("%w: unexpected auth packet type %d", ErrProtocol, p.typ)
		}
	}
	return fmt.Errorf("%w: missing auth response", ErrProtocol)
}

func (c *Client) writePacket(id, typ int32, body string) error {
	if c.timeout > 0 {
		if err := c.conn.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
			return err
		}
	}
	return writePacket(c.conn, id, typ, body)
}

func (c *Client) readPacket() (packet, error) {
	if c.timeout > 0 {
		if err := c.conn.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
			return packet{}, err
		}
	}
	return readPacket(c.conn, c.maxPacketLen)
}

func writePacket(w io.Writer, id, typ int32, body string) error {
	var buf bytes.Buffer
	length := int32(headerSize + len(body) + paddingSize)
	_ = binary.Write(&buf, binary.LittleEndian, length)
	_ = binary.Write(&buf, binary.LittleEndian, id)
	_ = binary.Write(&buf, binary.LittleEndian, typ)
	buf.WriteString(body)
	buf.Write([]byte{0x00, 0x00})
	_, err := w.Write(buf.Bytes())
	return err
}

func readPacket(r io.Reader, maxPacketLen int32) (packet, error) {
	var length int32
	if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
		return packet{}, err
	}
	if length < minPacketLen || length > maxPacketLen {
		return packet{}, fmt.Errorf("%w: packet length %d", ErrProtocol, length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return packet{}, err
	}
	if payload[length-2] != 0 || payload[length-1] != 0 {
		return packet{}, fmt.Errorf("%w: packet is not NUL terminated", ErrProtocol)
	}
	return packet{
		id:   int32(binary.LittleEndian.Uint32(payload[0:4])),
		typ:  int32(binary.LittleEndian.Uint32(payload[4:8])),
		body: string(payload[headerSize : length-paddingSize]),
	}, nil
}
