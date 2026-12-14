// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"fmt"
	"log/slog"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ClaimLFStaff is the namespaced JWT claim that indicates the user is LF staff.
// This claim is set by the CustomClaims Auth0 Action based on LDAP group
// membership (lf-staff group). Uses the lfxPrefix namespace per convention.
const ClaimLFStaff = "http://lfx.dev/claims/lf_staff"

// ClaimMCPBeta is the namespaced JWT claim that admits a signed-in person to
// the tools still in a closed beta. The CustomClaims Auth0 Action sets it
// from LDAP group membership, as it does ClaimLFStaff, so membership is
// managed outside this server and takes effect when the token refreshes.
const ClaimMCPBeta = "http://lfx.dev/claims/mcp_beta"

// AnonymousUserID is the sentinel user ID used when no authenticated user is
// present (e.g., stdio mode). Matches the convention used across LFX services
// such as Heimdall.
const AnonymousUserID = "_anonymous"

// Relation constants for V2 access-check. These define what project-level
// relationship is required, enforced inside tool handlers via the V2
// access-check endpoint (not at dispatch like MCP scopes).
const (
	// RelationWriter is required for tools that mutate project resources
	// (e.g., member onboarding).
	RelationWriter = "writer"
)

// --- Shared service tool infrastructure ---

// ServiceAuth holds the shared infrastructure needed by all service API tools
// for token exchange, slug resolution, and access-check. Both [OnboardingConfig]
// and [LensConfig] embed this struct.
type ServiceAuth struct {
	LFXAPIURL           string
	TokenExchangeClient *lfxv2.TokenExchangeClient
	// StaticLFXToken, when set, is used directly for the V2 access-check call
	// instead of exchanging an MCP token. See lfxv2.ClientConfig.StaticLFXToken.
	StaticLFXToken string
	DebugLogger    *slog.Logger
	SlugResolver   *lfxv2.SlugResolver
	AccessChecker  *lfxv2.AccessCheckClient
}

// AuthorizeProject performs the standard service tool authorization flow:
//  1. Resolve the caller's LFX authentication (MCP token exchange, or a static
//     LFX token in stdio mode)
//  2. Create V2 API clients (with token exchange)
//  3. Resolve the project slug to a V2 UUID
//  4. Verify the user has the required relation via access-check
//
// On success it returns the enriched context (with MCP token attached).
// On failure it returns an error — the MCP SDK automatically wraps returned
// errors into a CallToolResult with IsError set, so callers can propagate
// the error directly as the handler's error return value.
func (s *ServiceAuth) AuthorizeProject(ctx context.Context, req *mcp.CallToolRequest, slug, relation string) (context.Context, error) {
	logger := newToolLogger(ctx, req)

	// Create V2 clients.
	clients, err := lfxv2.NewClients(ctx, lfxv2.ClientConfig{
		APIDomain:           s.LFXAPIURL,
		TokenExchangeClient: s.TokenExchangeClient,
		StaticLFXToken:      s.StaticLFXToken,
		DebugLogger:         s.DebugLogger,
	})
	if err != nil {
		logger.Error("failed to create V2 clients", "error", err)
		return ctx, fmt.Errorf("failed to create V2 clients: %w", err)
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err = clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.Error("failed to resolve LFX authentication", "error", err)
		return ctx, fmt.Errorf("failed to resolve LFX authentication: %w", err)
	}

	// Resolve slug → UUID.
	projectUUID, err := s.SlugResolver.Resolve(ctx, clients, slug)
	if err != nil {
		logger.Error("failed to resolve project slug", "error", err, "slug", slug)
		return ctx, slugResolveError(slug, err)
	}

	// Get exchanged V2 token for access-check.
	v2Token, err := clients.GetExchangedToken(ctx)
	if err != nil {
		logger.Error("failed to get V2 token", "error", err)
		return ctx, fmt.Errorf("failed to get V2 token: %w", err)
	}

	// Check project access.
	if err := s.AccessChecker.CheckProjectAccess(ctx, v2Token, projectUUID, relation); err != nil {
		logger.Warn("access denied", "error", err, "slug", slug, "relation", relation)
		return ctx, err
	}

	return ctx, nil
}

// --- Helpers ---

// IsLFStaff returns true if the authenticated user has the lf_staff custom
// claim set to true in their JWT. This claim is injected by an Auth0 Action
// based on LDAP group membership (lf-staff group).
func IsLFStaff(tokenInfo *auth.TokenInfo) bool {
	if tokenInfo == nil || tokenInfo.Extra == nil {
		return false
	}
	staff, ok := tokenInfo.Extra[ClaimLFStaff].(bool)
	return ok && staff
}

// ClientID returns the OAuth client identifier from the caller's token, or an
// empty string when unavailable (for example in stdio mode).
func ClientID(tokenInfo *auth.TokenInfo) string {
	if tokenInfo == nil || tokenInfo.Extra == nil {
		return ""
	}
	clientID, _ := tokenInfo.Extra[ClaimClientID].(string)
	return clientID
}

// IsMachineAccount returns true if the caller's token belongs to a machine
// (client-credentials/M2M) account rather than a human user, per the
// auth.MachineAccountExtraKey flag set at verification time. Auth0 never runs
// post-login Actions for client-credentials grants, so these tokens never
// carry the lf_staff claim regardless of which client they were issued to.
func IsMachineAccount(tokenInfo *auth.TokenInfo) bool {
	if tokenInfo == nil || tokenInfo.Extra == nil {
		return false
	}
	isMachine, _ := tokenInfo.Extra[lfxauth.MachineAccountExtraKey].(bool)
	return isMachine
}
