// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the LFX auth service on
// the platform message bus (NATS request/reply).
//
// It serves the staff-claim-only brokered account lookups and nothing else:
// no tool that acts with the caller's token and no read of a platform
// resource goes through the bus. The package only sends requests, on three
// subjects, and exports only Connect, Close and the typed lookups with their
// result and error types. The connection, the generic request and the
// subject names stay inside it, so no other package of this server can reach
// the bus. A fourth subject is agreed with the repository's maintainers
// before it is built (ARCHITECTURE.md).
package authsvc

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
)

// bus is the one bus operation the lookups need. The connection implements
// it; tests pass a fake.
type bus interface {
	request(ctx context.Context, msg *nats.Msg) (*nats.Msg, error)
}

type natsBus struct {
	nc *nats.Conn
}

func (b natsBus) request(ctx context.Context, msg *nats.Msg) (*nats.Msg, error) {
	return b.nc.RequestMsgWithContext(ctx, msg)
}

// errConnect is the one error Connect returns. The transport's own error is
// left out because it can quote the address.
var errConnect = errors.New("authsvc: the message bus address could not be used")

// Connect opens the process's one connection to the platform message bus. It
// is never a start-up dependency: it does not wait for the bus, an
// unreachable bus is retried for as long as the process runs, and until it
// answers every lookup fails at once. It returns an error only for an address
// that cannot be used at all. Neither the error nor a log line holds the
// address.
func Connect(url string, logger *slog.Logger) (*Client, error) {
	connected := func(*nats.Conn) { logger.Info("auth service message bus connected") }
	nc, err := nats.Connect(url,
		nats.Name("lfx-mcp-server"),
		nats.Timeout(5*time.Second),
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
		// No buffering while disconnected: a request made then fails at once
		// instead of being sent late.
		nats.ReconnectBufSize(-1),
		nats.ConnectHandler(connected),
		nats.ReconnectHandler(connected),
		nats.DisconnectErrHandler(func(nc *nats.Conn, _ error) {
			if !nc.IsClosed() {
				logger.Warn("auth service message bus disconnected")
			}
		}),
	)
	if err != nil {
		return nil, errConnect
	}
	return &Client{bus: natsBus{nc: nc}, closeBus: nc.Close}, nil
}

// Close closes the connection.
func (c *Client) Close() {
	if c.closeBus != nil {
		c.closeBus()
	}
}
