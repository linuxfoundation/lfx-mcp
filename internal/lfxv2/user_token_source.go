// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package lfxv2 provides client utilities for interacting with LFX v2 APIs, including OAuth2 token exchange.
package lfxv2

import (
	"context"
	"errors"
	"fmt"
	"time"

	gocache "github.com/patrickmn/go-cache"
	"golang.org/x/sync/singleflight"
)

const tokenExpiryBuffer = 5 * time.Minute

// ErrNoUserToken is returned by UserTokenSource when the request carries no
// signed-in person's MCP token: stdio, static API-key and M2M callers.
var ErrNoUserToken = errors.New("this API is only available to a signed-in user")

// UserTokenSource exchanges the caller's MCP token for a token for the
// audience of its TokenExchangeClient, and caches it per MCP token.
//
// Unlike Clients, it never falls back to client_credentials. APIs that apply
// tiers and rate limits per LFID (the Insights API, ADR-0027) must see the
// person, so a machine identity shared by every M2M caller would be wrong.
type UserTokenSource struct {
	exchanger *TokenExchangeClient
	cache     *gocache.Cache
	// inflight holds one exchange per MCP token, so parallel tool calls from
	// one session on a cold cache cost Auth0 one request, not one each.
	inflight singleflight.Group
}

// NewUserTokenSource returns a UserTokenSource that exchanges through exchanger.
func NewUserTokenSource(exchanger *TokenExchangeClient) (*UserTokenSource, error) {
	if exchanger == nil {
		return nil, fmt.Errorf("token exchange client is required")
	}
	return &UserTokenSource{
		exchanger: exchanger,
		cache:     gocache.New(gocache.NoExpiration, 10*time.Minute),
	}, nil
}

// GetToken returns the exchanged token for the MCP token in ctx. It
// implements serviceapi.TokenSource.
func (s *UserTokenSource) GetToken(ctx context.Context) (string, error) {
	mcpToken := mcpTokenFromContext(ctx)
	if mcpToken == "" || mcpToken == apiKeyMCPToken || isM2MToken(mcpToken) {
		return "", ErrNoUserToken
	}

	if cached, found := s.cache.Get(mcpToken); found {
		return cached.(string), nil
	}

	// The exchange is shared, so it runs without the first caller's
	// cancellation: one caller giving up must not fail the others. The
	// exchange client's own timeout still bounds it.
	shared := context.WithoutCancel(ctx)
	result := s.inflight.DoChan(mcpToken, func() (any, error) {
		return s.cachedOrExchange(shared, mcpToken)
	})
	select {
	case r := <-result:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// cachedOrExchange checks the cache again because a caller can miss it and
// only then start a flight, after an earlier flight already cached a token.
func (s *UserTokenSource) cachedOrExchange(ctx context.Context, mcpToken string) (string, error) {
	if cached, found := s.cache.Get(mcpToken); found {
		return cached.(string), nil
	}

	resp, err := s.exchanger.ExchangeToken(ctx, mcpToken)
	if err != nil {
		return "", err
	}
	if resp.AccessToken == "" {
		return "", fmt.Errorf("token exchange returned no access token")
	}

	// go-cache treats a negative TTL as "never expires", so a token that is
	// already inside the buffer must not be stored at all.
	if ttl := time.Duration(resp.ExpiresIn)*time.Second - tokenExpiryBuffer; ttl > 0 {
		s.cache.Set(mcpToken, resp.AccessToken, ttl)
	}

	return resp.AccessToken, nil
}
