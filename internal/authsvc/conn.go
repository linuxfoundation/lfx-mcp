// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the platform message bus
// (NATS request/reply), for the LFX auth service's two subjects and the v1
// sync helper's one.
//
// It serves the staff-claim-only brokered account lookups and nothing else:
// no tool that acts with the caller's token and no read of a platform
// resource goes through the bus. The package only sends requests, on three
// subjects, and exports only Connect, Close and the typed lookups with their
// result and error types. The connection, the generic request and the
// subject names stay inside it, so no other package of this server can reach
// the bus. A fourth subject is agreed with the repository's maintainers
// before it is built (ARCHITECTURE.md). It imports the NATS client and the
// standard library only.
package authsvc

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
)

// bus is the one bus operation the lookups need. The connection implements
// it; tests pass a fake.
type bus interface {
	request(ctx context.Context, msg *nats.Msg) (*nats.Msg, error)
}

// dial opens the connection. Tests replace it.
var dial = nats.Connect

var (
	// errConnect is the one error Connect returns. It leaves the address out.
	errConnect = errors.New("authsvc: the message bus address could not be used")
	// errNotConnected fails a request made while the connection is down.
	errNotConnected = errors.New("authsvc: not connected to the message bus")
)

// natsBus is the process's connection to the platform message bus. nc is nil
// until the first dial returns. up follows the connection's own events: a
// request is not handed to a connection that is down, because the NATS
// client holds its lock while it reconnects and the request would wait
// behind the attempt instead of failing at once.
type natsBus struct {
	up     atomic.Bool
	mu     sync.Mutex
	nc     *nats.Conn
	closed bool
}

func (b *natsBus) request(ctx context.Context, msg *nats.Msg) (*nats.Msg, error) {
	b.mu.Lock()
	nc := b.nc
	b.mu.Unlock()
	if nc == nil || !b.up.Load() {
		return nil, errNotConnected
	}
	return nc.RequestMsgWithContext(ctx, msg)
}

// connected hands over the dialled connection, or closes it when the client
// was closed meanwhile.
func (b *natsBus) connected(nc *nats.Conn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		nc.Close()
		return
	}
	b.nc = nc
}

func (b *natsBus) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.nc != nil {
		b.nc.Close()
	}
}

// Connect starts the process's one connection to the platform message bus
// and returns at once: the bus is never a start-up dependency. The
// connection is made in the background and retried for as long as the
// process runs; until it is up, and whenever it is down, every lookup fails
// at once. Connect returns an error only for an address that cannot be one.
// Neither the error nor a log line holds the address.
//
// traceparent gives the value of the traceparent header of a request made
// under a context; nil sends none.
func Connect(address string, logger *slog.Logger, traceparent func(context.Context) string) (*Client, error) {
	if !validAddress(address) {
		return nil, errConnect
	}
	b := &natsBus{}
	up := func(*nats.Conn) {
		b.up.Store(true)
		logger.Info("auth service message bus connected")
	}
	go func() {
		nc, err := dial(address,
			nats.Name("lfx-mcp-server"),
			nats.Timeout(5*time.Second),
			nats.RetryOnFailedConnect(true),
			nats.MaxReconnects(-1),
			nats.ReconnectWait(2*time.Second),
			// No buffering while disconnected: a request made then fails at
			// once instead of being sent late.
			nats.ReconnectBufSize(-1),
			nats.ConnectHandler(up),
			nats.ReconnectHandler(up),
			nats.DisconnectErrHandler(func(nc *nats.Conn, _ error) {
				b.up.Store(false)
				if !nc.IsClosed() {
					logger.Warn("auth service message bus disconnected")
				}
			}),
		)
		if err != nil {
			logger.Warn("auth service message bus connection could not be set up - the LF account tools will fail")
			return
		}
		b.connected(nc)
	}()
	return &Client{bus: b, closeBus: b.close, traceparent: traceparent}, nil
}

// validAddress reports whether address is a comma-separated list of server
// URLs, each with a host.
func validAddress(address string) bool {
	for _, server := range strings.Split(address, ",") {
		server = strings.TrimSpace(server)
		if !strings.Contains(server, "://") {
			server = "nats://" + server
		}
		if u, err := url.Parse(server); err != nil || u.Hostname() == "" {
			return false
		}
	}
	return true
}

// Close closes the connection.
func (c *Client) Close() {
	if c.closeBus != nil {
		c.closeBus()
	}
}
