package rcon

import (
	"context"
	"fmt"
	"time"
)

// Dialer repeatedly connects and authenticates until it succeeds or its
// context ends. The zero RetryInterval uses DefaultRetryInterval.
type Dialer struct {
	Addr          string
	Password      string
	Options       Options
	RetryInterval time.Duration
}

// Dial keeps trying until the server accepts the connection and password.
// The last dial error is included when the context ends first.
func (d Dialer) Dial(ctx context.Context) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts := d.Options.withDefaults()
	if d.RetryInterval > 0 {
		opts.RetryInterval = d.RetryInterval
	}

	var lastErr error
	for {
		client, err := Dial(d.Addr, d.Password, opts)
		if err == nil {
			return client, nil
		}
		lastErr = err

		timer := time.NewTimer(opts.RetryInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return nil, fmt.Errorf("rcon: dial %s: %w (last error: %v)", d.Addr, ctx.Err(), lastErr)
		case <-timer.C:
		}
	}
}

// Reconnect closes the current connection and establishes a fresh
// authenticated one using the address and password from Dial. It retries
// until ctx ends.
func (c *Client) Reconnect(ctx context.Context) error {
	if c.addr == "" {
		return ErrNoAddress
	}
	if c.conn != nil {
		_ = c.conn.Close()
	}

	dialer := Dialer{
		Addr:     c.addr,
		Password: c.password,
		Options: Options{
			Timeout:      c.timeout,
			MaxPacketLen: c.maxPacketLen,
		},
		RetryInterval: c.retryInterval,
	}
	fresh, err := dialer.Dial(ctx)
	if err != nil {
		return err
	}

	c.conn = fresh.conn
	c.addr = fresh.addr
	c.password = fresh.password
	c.timeout = fresh.timeout
	c.maxPacketLen = fresh.maxPacketLen
	c.retryInterval = fresh.retryInterval
	c.nextID = fresh.nextID
	return nil
}
