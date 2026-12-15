// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"expvar"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	// The published image has no zone files, so the binary carries the IANA
	// time zone database: without it time.LoadLocation fails for every zone
	// but UTC, and the meeting write tools reject every valid timezone.
	_ "time/tzdata"

	"github.com/knadh/koanf/providers/basicflag"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/v2"
	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	localOtel "github.com/linuxfoundation/lfx-mcp/internal/otel"
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	slogotel "github.com/remychantenay/slog-otel"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

// The gen_ai/mcp semantic conventions are still experimental and were dropped
// from the stable go.opentelemetry.io/otel/semconv package as of v1.42.0. We
// define the attribute keys locally, matching the spec at
// https://opentelemetry.io/docs/specs/semconv/gen-ai/mcp/, until they
// stabilize and reappear in a semconv release.
var (
	mcpMethodNameKey       = attribute.Key("mcp.method.name")
	mcpSessionIDKey        = attribute.Key("mcp.session.id")
	mcpProtocolVersionKey  = attribute.Key("mcp.protocol.version")
	genAIToolNameKey       = attribute.Key("gen_ai.tool.name")
	genAIOperationNameKey  = attribute.Key("gen_ai.operation.name")
	genAIOperationExecTool = genAIOperationNameKey.String("execute_tool")
)

// Config holds all configuration for the LFX MCP server.
type Config struct {
	Mode                      string       `koanf:"mode"`
	HTTP                      HTTPConfig   `koanf:"http"`
	MCPAPI                    MCPAPIConfig `koanf:"mcp_api"`
	ClientID                  string       `koanf:"client_id"`
	ClientSecret              string       `koanf:"client_secret"`
	ClientAssertionSigningKey string       `koanf:"client_assertion_signing_key"`
	TokenEndpoint             string       `koanf:"token_endpoint"`
	LFXAPIURL                 string       `koanf:"lfx_api_url"`
	// LFXToken is a pre-obtained LFX bearer token (e.g. from `lfx auth
	// token`), used directly for all API calls instead of SSO, CTE, or M2M
	// flows. Stdio mode only; see the README for usage with lfx-cli.
	LFXToken     string   `koanf:"lfx_token"`
	Tools        []string `koanf:"tools"`
	Debug        bool     `koanf:"debug"`
	DebugTraffic bool     `koanf:"debug_traffic"`
	// APICredentials is a consumer-key→shared-secret map for static API-key auth.
	// TEMPORARY: stop-gap for MCP clients that cannot complete OAuth2.
	APICredentials map[string]string `koanf:"api_credentials"`

	// Service API configuration.
	OnboardingAPIURL      string `koanf:"onboarding_api_url"`
	OnboardingAPIAudience string `koanf:"onboarding_api_audience"`
	LensAPIURL            string `koanf:"lens_api_url"`
	LensAPIAudience       string `koanf:"lens_api_audience"`
	InsightsAPIURL        string `koanf:"insights_api_url"`
	InsightsAPIAudience   string `koanf:"insights_api_audience"`
	// InsightsToken is a developer's Insights personal access token (lfi_...).
	// Dev and staging have no Insights API, so this is the only way to run
	// the Insights tools before prod. Stdio mode only: in HTTP mode one
	// person's token would answer for every caller.
	InsightsToken string `koanf:"insights_token"`

	// Suites are the tool suites a stdio server lists (tools.ToolSuites). In
	// HTTP mode each request selects its own, so the setting is refused there.
	Suites []string `koanf:"suites"`

	// NATSURL is the address of the LFX platform message bus, which the LF
	// account tools use to ask the auth service. Empty: those tools answer
	// "not configured".
	NATSURL string `koanf:"nats_url"`

	// Feature flags.
	CommitteesAsGroups bool `koanf:"committees_as_groups"`
}

// HTTPConfig holds HTTP transport configuration.
type HTTPConfig struct {
	Host string `koanf:"host"`
	Port int    `koanf:"port"`
}

// MCPAPIConfig holds MCP API configuration for OAuth Protected Resource Metadata.
type MCPAPIConfig struct {
	PublicURL   string   `koanf:"public_url"`
	AuthServers []string `koanf:"auth_servers"`
	Scopes      []string `koanf:"scopes"`
}

// Build-time variables set via ldflags.
var (
	// Version is the application version, set at build time via -ldflags.
	// On a tagged commit this is the tag (e.g. v0.4.1); between tags it includes
	// the offset and short hash (e.g. v0.4.1-3-gabcdef0); a -dirty suffix is
	// appended when there are uncommitted changes.
	Version = "dev"
)

const errKey = "error"

// shutdownTimeout bounds how long graceful shutdown (HTTP server drain,
// OTel span/metric/log flush) is allowed to block before the process exits
// anyway.
const shutdownTimeout = 10 * time.Second

// committeeToGroupToolNames maps committee-mode tool names to their group-mode equivalents.
var committeeToGroupToolNames = map[string]string{
	"search_committees":         "search_groups",
	"get_committee":             "get_group",
	"get_committee_member":      "get_group_member",
	"search_committee_members":  "search_group_members",
	"create_committee":          "create_group",
	"update_committee":          "update_group",
	"update_committee_settings": "update_group_settings",
	"delete_committee":          "delete_group",
	"create_committee_member":   "create_group_member",
	"update_committee_member":   "update_group_member",
	"delete_committee_member":   "delete_group_member",
}

// groupToCommitteeToolNames is the reverse of committeeToGroupToolNames, mapping
// group-mode tool names back to their canonical committee-mode equivalents.
var groupToCommitteeToolNames = func() map[string]string {
	m := make(map[string]string, len(committeeToGroupToolNames))
	for committee, group := range committeeToGroupToolNames {
		m[group] = committee
	}
	return m
}()

// defaultTools is the list of tools enabled by default.
var defaultTools = []string{
	"user_info",
	"search_projects",
	"get_project",
	"search_committees",
	"get_committee",
	"get_committee_member",
	"search_committee_members",
	"create_committee",
	"update_committee",
	"update_committee_settings",
	"delete_committee",
	"create_committee_member",
	"update_committee_member",
	"delete_committee_member",
	"get_mailing_list_service",
	"get_mailing_list",
	"get_mailing_list_member",
	"search_mailing_lists",
	"search_mailing_list_members",
	"search_members",
	"get_member_membership",
	"get_membership_key_contacts",
	"get_membership_key_contact",
	"create_membership_key_contact",
	"update_membership_key_contact",
	"delete_membership_key_contact",
	"search_meetings",
	"get_meeting",
	"create_meeting",
	"update_meeting",
	"delete_meeting",
	"add_meeting_registrant",
	"search_meeting_registrants",
	"get_meeting_registrant",
	"search_past_meeting_participants",
	"get_past_meeting_participant",
	"search_past_meeting_summaries",
	"get_past_meeting_summary",
	"search_past_meetings",
	"get_past_meeting",
	"search_meeting_attachments",
	// "list_membership_actions", // TODO: uncomment when guided onboarding flow is ready.
	"list_discord_roles",
	"find_discord_role",
	"find_discord_user",
	"check_discord_user_role",
	"assign_discord_role",
	"list_email_templates",
	"send_email",
	"query_lfx_lens",
	"explore_lfx_semantic_layer",
	"query_lfx_semantic_layer",
	"read_lfx_semantic_layer_guidance",
	"search_b2b_orgs",
	// TOOLS-1 (LFXV2-2891): caller-visibility counts and governance/meeting lookups.
	"count_lfx_resources",
	"get_org_committee_seats",
	"audit_committee_coverage",
	// LF account lookup: registered only for staff-claim callers (see
	// tools.IsStaffClaimCaller).
	"get_lf_account",
	"search_lf_accounts",
	// LFX Insights: listed only for a request that selects the insights-tools
	// suite (tools.ToolSuites), and only once insights_api_url is set.
	"explore_lfx_insights",
	"query_lfx_insights",
}

var logger *slog.Logger

// schemaCache is shared across per-request server instances in HTTP/stateless mode.
// It caches the reflection-based JSON schema for each tool argument type so that
// schemas are computed only once rather than on every incoming request.
var schemaCache = mcp.NewSchemaCache()

// splitTrimmed splits a comma-separated string into a slice, trimming
// whitespace from each entry. An empty input yields a non-nil, zero-length
// slice (rather than a slice containing a single empty string) so that
// unset values are distinguishable from a single-element list. Any other
// input that produces an empty entry after trimming (e.g. "," or a
// trailing comma) is rejected as malformed, rather than silently dropped,
// so that security-sensitive list fields such as mcp_api.auth_servers fail
// loudly rather than fail open when misconfigured.
func splitTrimmed(value string) ([]string, error) {
	if value == "" {
		return []string{}, nil
	}
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("value %q contains an empty entry; expected a comma-separated list with no blank entries", value)
		}
		result = append(result, p)
	}
	return result, nil
}

// splitSuites keeps blank entries of the suites setting for tools.ParseSuites
// to skip, so a list that a request may carry is accepted here too.
func splitSuites(value string) []string {
	if value == "" {
		return []string{}
	}
	return strings.Split(value, ",")
}

// loadConfig reads the server's configuration: the command-line flags in
// args first, which provide the defaults, then the LFXMCP_ environment
// variables, which override them. It exits the process on a value it cannot
// read.
func loadConfig(args []string) Config {
	k := koanf.New(".")

	// Define flags.
	f := flag.NewFlagSet("lfx-mcp-server", flag.ExitOnError)
	f.Usage = func() {
		// Writing usage text to the flag output is best-effort; errors here are not recoverable.
		_, _ = fmt.Fprintf(f.Output(), "lfx-mcp-server %s\n\nUsage:\n", Version)
		f.PrintDefaults()
	}
	f.String("mode", "stdio", "Transport mode: stdio or http")
	f.String("http.host", "127.0.0.1", "Host to bind to for HTTP transport")
	f.Int("http.port", 8080, "Port to listen on for HTTP transport")
	f.String("mcp_api.public_url", "", "Public URL for MCP API (for OAuth PRM; if not set, uses http://host:port/mcp)")
	f.String("mcp_api.auth_servers", "https://sso.linuxfoundation.org/", "Comma-separated list of authorization server URLs for OAuth PRM and the user_info tool's /userinfo endpoint")
	f.String("mcp_api.scopes", "", "Comma-separated list of OAuth scopes for PRM")
	f.String("client_id", "", "OAuth client ID for authentication")
	f.String("client_secret", "", "OAuth client secret (ignored if client_assertion_signing_key is set)")
	f.String("client_assertion_signing_key", "", "PEM-encoded RSA private key for client assertion (takes precedence over client_secret)")
	f.String("token_endpoint", "", "OAuth2 token endpoint URL for token exchange")
	f.String("lfx_api_url", "", "LFX API base URL and OAuth2 audience")
	f.String("lfx_token", "", "Pre-obtained LFX bearer token, used directly for all LFX API calls (stdio mode only; e.g. from 'lfx auth token')")
	f.String("tools", strings.Join(defaultTools, ","), "Comma-separated list of tools to enable")
	f.Bool("debug", false, "Enable debug logging")
	f.Bool("debug_traffic", false, "Enable HTTP request/response debug logging for outbound LFX API calls")
	f.Bool("committees_as_groups", false, "Rebrand committee tools to use 'group' terminology (feature flag)")
	f.String("onboarding_api_url", "", "Base URL of the member onboarding service")
	f.String("onboarding_api_audience", "", "Auth0 resource server audience for the member onboarding API")
	f.String("lens_api_url", "", "Base URL of the LFX Lens service")
	f.String("lens_api_audience", "", "Auth0 resource server audience for the LFX Lens API")
	f.String("insights_api_url", "", "Base URL of the LFX Insights API, without the version path")
	f.String("insights_api_audience", "", "Auth0 resource server audience for the LFX Insights API (token exchange, HTTP mode only)")
	f.String("insights_token", "", "Insights personal access token (lfi_...), sent as-is to the Insights API (stdio mode only, for local development)")
	f.String("suites", "", "Comma-separated tool suites to list (stdio mode only; in HTTP mode each request selects its own)")
	f.String("nats_url", "", "URL of the LFX platform message bus (NATS), used by the LF account tools")

	if err := f.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to parse flags: %v\n", err)
		os.Exit(1)
	}

	// Load flags first (provides defaults).
	if err := k.Load(basicflag.ProviderWithValue(f, ".", func(key string, value string) (string, interface{}) {
		// Handle comma-separated lists. An empty value must yield an empty slice
		// rather than falling through as a bare string: mapstructure's
		// StringToSliceHookFunc splits "" into []string{""} (length 1), which would
		// make len(cfg.MCPAPI.AuthServers) > 0 true even when unset.
		if key == "suites" {
			return key, splitSuites(value)
		}
		if key == "tools" || key == "mcp_api.auth_servers" || key == "mcp_api.scopes" {
			result, err := splitTrimmed(value)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Invalid value for -%s flag: %v\n", key, err)
				os.Exit(1)
			}
			return key, result
		}
		return key, value
	}, k), nil); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load flags: %v\n", err)
		os.Exit(1)
	}

	// Load configuration from environment variables with LFXMCP_ prefix (overrides flags).
	if err := k.Load(env.Provider(".", env.Opt{
		Prefix: "LFXMCP_",
		TransformFunc: func(k, v string) (string, any) {
			key := strings.ToLower(strings.TrimPrefix(k, "LFXMCP_"))
			// Replace underscores with dots for nested config (e.g., MCP_API_AUTH_SERVERS -> mcp_api.auth_servers).
			key = strings.ReplaceAll(key, "mcp_api_", "mcp_api.")
			key = strings.ReplaceAll(key, "http_", "http.")
			// Handle comma-separated lists. An empty value must yield an empty
			// slice rather than a bare string (see the flag provider above for why).
			if key == "suites" {
				return key, splitSuites(v)
			}
			if key == "tools" || key == "mcp_api.auth_servers" || key == "mcp_api.scopes" {
				result, err := splitTrimmed(v)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Invalid value for %s: %v\n", k, err)
					os.Exit(1)
				}
				return key, result
			}
			// TEMPORARY: map LFXMCP_API_CREDENTIALS_<KEY>=<secret> env vars into the
			// api_credentials koanf map. Each env var contributes one entry.
			// Remove this block when static API key support is retired.
			const apiCredPrefix = "api_credentials_"
			if strings.HasPrefix(key, apiCredPrefix) {
				credKey := strings.TrimPrefix(key, apiCredPrefix)
				if credKey != "" {
					return "api_credentials." + credKey, v
				}
			}
			return key, v
		},
	}), nil); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load environment variables: %v\n", err)
		os.Exit(1)
	}

	// Unmarshal configuration.
	var cfg Config
	if err := k.Unmarshal("", &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to unmarshal config: %v\n", err)
		os.Exit(1)
	}
	return cfg
}

func main() {
	cfg := loadConfig(os.Args[1:])

	// Initialize logger with JSON handler.
	// In stdio mode, logs must go to stderr to avoid interfering with MCP protocol on stdout.
	logOptions := &slog.HandlerOptions{}

	// Optional debug logging.
	if cfg.Debug {
		logOptions.Level = slog.LevelDebug
		logOptions.AddSource = true
	}

	logOutput := os.Stdout
	if cfg.Mode == "stdio" {
		logOutput = os.Stderr
	}

	// Build the handler chain: JSON → slog-otel (injects trace_id/span_id from context).
	jsonHandler := slog.NewJSONHandler(logOutput, logOptions)
	otelHandler := slogotel.OtelHandler{Next: jsonHandler}
	logger = slog.New(otelHandler)
	slog.SetDefault(logger)

	// Initialise the OpenTelemetry SDK.  A no-op provider is installed when
	// OTEL_TRACES_EXPORTER is unset (the default), so stdio/local-dev has zero
	// overhead.  The shutdown func is passed to the server runner so it can be
	// flushed inside the graceful shutdown path with a bounded context.
	otelCfg, otelShutdown, err := localOtel.SetupSDK(context.Background(), Version)
	if err != nil {
		logger.Error("failed to initialise OpenTelemetry SDK", errKey, err)
		os.Exit(1)
	}

	// Configure user_info tool if auth servers are configured.
	if len(cfg.MCPAPI.AuthServers) > 0 {
		// Build complete userinfo endpoint URL from first auth server.
		authServerURL := strings.TrimSuffix(cfg.MCPAPI.AuthServers[0], "/")
		userInfoEndpoint := authServerURL + "/userinfo"
		tools.SetUserInfoConfig(&tools.UserInfoConfig{
			UserInfoEndpoint: userInfoEndpoint,
			HTTPClient:       &http.Client{Timeout: 30 * time.Second},
			StaticToken:      cfg.LFXToken,
		})
	}

	// Configure project tools if either token exchange or a static LFX token
	// is configured. The static token (stdio mode only) bypasses token
	// exchange entirely, so it needs neither TokenEndpoint nor ClientID.
	haveTokenExchange := cfg.TokenEndpoint != "" && cfg.ClientID != ""
	haveStaticToken := cfg.LFXToken != ""
	if cfg.LFXAPIURL != "" && (haveTokenExchange || haveStaticToken) {
		var tokenExchangeClient *lfxv2.TokenExchangeClient
		if haveTokenExchange {
			var err error
			tokenExchangeClient, err = newTokenExchangeClient(cfg, cfg.LFXAPIURL)
			if err != nil {
				logger.Warn("failed to create token exchange client", errKey, err)
			}
		}

		if tokenExchangeClient == nil && !haveStaticToken {
			logger.Warn("project and committee tools will not be available")
		} else {
			var debugLogger *slog.Logger
			if cfg.DebugTraffic {
				debugLogger = logger
			}
			// Shared HTTP client for all LFX API calls: OTel transport so upstream
			// service calls appear as child spans.
			lfxHTTPClient := &http.Client{
				Timeout:   30 * time.Second,
				Transport: otelhttp.NewTransport(http.DefaultTransport),
			}
			// Create a single shared Clients instance so that the token cache
			// persists across requests, eliminating redundant token-exchange
			// round-trips to Auth0 on every tool invocation.
			sharedClients, err := lfxv2.NewClients(context.Background(), lfxv2.ClientConfig{
				APIDomain:           cfg.LFXAPIURL,
				TokenExchangeClient: tokenExchangeClient,
				StaticLFXToken:      cfg.LFXToken,
				DebugLogger:         debugLogger,
				HTTPClient:          lfxHTTPClient,
			})

			if err != nil {
				logger.Warn("failed to create shared LFX v2 clients - LFX API tools will not be available", errKey, err)
			} else {
				tools.SetProjectConfig(&tools.ProjectConfig{
					Clients: sharedClients,
				})
				tools.SetCommitteeConfig(&tools.CommitteeConfig{
					Clients: sharedClients,
				})
				tools.SetMailingListConfig(&tools.MailingListConfig{
					Clients: sharedClients,
				})
				tools.SetMemberConfig(&tools.MemberConfig{
					Clients: sharedClients,
				})
				tools.SetMeetingConfig(&tools.MeetingConfig{
					Clients: sharedClients,
				})
				tools.SetOrgSeatsConfig(&tools.OrgSeatsConfig{
					Clients: sharedClients,
				})
			}

			// Configure service API infrastructure (shared across onboarding, lens, etc.).
			slugResolver := lfxv2.NewSlugResolver()
			accessChecker := lfxv2.NewAccessCheckClient(cfg.LFXAPIURL, &http.Client{Timeout: 30 * time.Second})

			sharedAuth := tools.ServiceAuth{
				LFXAPIURL:           cfg.LFXAPIURL,
				TokenExchangeClient: tokenExchangeClient,
				StaticLFXToken:      cfg.LFXToken,
				DebugLogger:         debugLogger,
				SlugResolver:        slugResolver,
				AccessChecker:       accessChecker,
			}

			// Shared M2M credentials for client credentials grants.
			ccBase := lfxv2.ClientCredentialsConfig{
				TokenEndpoint:             cfg.TokenEndpoint,
				ClientID:                  cfg.ClientID,
				ClientSecret:              cfg.ClientSecret,
				ClientAssertionSigningKey: cfg.ClientAssertionSigningKey,
			}

			if cfg.OnboardingAPIURL != "" && cfg.OnboardingAPIAudience != "" {
				ccCfg := ccBase
				ccCfg.Audience = cfg.OnboardingAPIAudience
				ccClient, err := lfxv2.NewClientCredentialsClient(ccCfg)
				if err != nil {
					logger.Warn("failed to create onboarding client credentials client", errKey, err)
				} else {
					onboardingClient, err := serviceapi.NewClient(serviceapi.Config{
						BaseURL:     cfg.OnboardingAPIURL,
						TokenSource: ccClient,
						// Wrap with OTel transport so onboarding API calls appear as
						// child spans under the active request trace.
						HTTPClient:  &http.Client{Timeout: 30 * time.Second, Transport: otelhttp.NewTransport(http.DefaultTransport)},
						DebugLogger: debugLogger,
					})
					if err != nil {
						logger.Warn("failed to create onboarding service client", errKey, err)
					} else {
						tools.SetOnboardingConfig(&tools.OnboardingConfig{
							ServiceAuth:   sharedAuth,
							ServiceClient: onboardingClient,
						})
						logger.Info("onboarding service tools configured", "url", cfg.OnboardingAPIURL)
					}
				}
			}

			if cfg.LensAPIURL != "" && cfg.LensAPIAudience != "" {
				ccCfg := ccBase
				ccCfg.Audience = cfg.LensAPIAudience
				ccClient, err := lfxv2.NewClientCredentialsClient(ccCfg)
				if err != nil {
					logger.Warn("failed to create Lens client credentials client", errKey, err)
				} else {
					lensClient, err := serviceapi.NewClient(serviceapi.Config{
						BaseURL:     cfg.LensAPIURL,
						TokenSource: ccClient,
						// Wrap with OTel transport so Lens API calls appear as child
						// spans under the active request trace.
						HTTPClient:  &http.Client{Timeout: 120 * time.Second, Transport: otelhttp.NewTransport(http.DefaultTransport)},
						DebugLogger: debugLogger,
					})
					if err != nil {
						logger.Warn("failed to create Lens service client", errKey, err)
					} else {
						tools.SetLensConfig(&tools.LensConfig{
							ServiceAuth:   sharedAuth,
							ServiceClient: lensClient,
						})
						logger.Info("LFX Lens tools configured", "url", cfg.LensAPIURL)
					}
				}
			}
		}
	}

	if err := validateInsightsToken(cfg); err != nil {
		logger.With(errKey, err).Error("invalid configuration")
		os.Exit(1)
	}
	if err := validateSuites(cfg); err != nil {
		logger.With(errKey, err).Error("invalid configuration")
		os.Exit(1)
	}
	if cfg.InsightsToken != "" {
		logger.Warn("insights_token is set: the Insights tools call the Insights API with this personal access token. For local development only.")
	}

	var insightsDebugLogger *slog.Logger
	if cfg.DebugTraffic {
		insightsDebugLogger = logger
	}
	if insights, err := newInsightsConfig(cfg, insightsDebugLogger); err != nil {
		logger.Warn("failed to create Insights API client - Insights tools will not be available", errKey, err)
	} else if insights != nil {
		tools.SetInsightsConfig(insights)
		logger.Info("LFX Insights API client configured", "url", cfg.InsightsAPIURL)
	}

	// Connect the LF account tools to the auth service on the platform
	// message bus. The bus is never a start-up dependency: Connect does not
	// wait for it, and a server without it serves every other tool. No log
	// line here holds the address.
	if cfg.NATSURL != "" {
		if !accountLookupWired(cfg) {
			logger.Warn("nats_url is set but mcp_api.auth_servers is not - the LF account tools need a signed-in caller and will not be available")
		} else if accountClient, err := authsvc.Connect(cfg.NATSURL, logger, localOtel.Traceparent); err != nil {
			logger.Warn("failed to set up the message bus connection - the LF account tools will not be available", errKey, err)
		} else {
			defer accountClient.Close()
			tools.SetLFAccountConfig(&tools.LFAccountConfig{Client: accountClient})
			logger.Info("LF account tools configured")
		}
	}

	// Validate configuration for HTTP mode.
	if cfg.Mode == "http" {
		if len(cfg.MCPAPI.AuthServers) == 0 {
			logger.Warn("mcp_api.auth_servers not configured - OAuth metadata endpoint will not be available")
		}
		if cfg.LFXAPIURL == "" {
			logger.Warn("lfx_api_url not configured - token exchange will not be available")
		}
		if cfg.LFXToken != "" {
			logger.With(errKey, fmt.Errorf("lfx_token is only supported in stdio mode")).Error("invalid configuration")
			os.Exit(1)
		}
	}

	// Run server based on mode.
	switch cfg.Mode {
	case "stdio":
		runStdioServer(cfg, otelCfg, otelShutdown)
	case "http":
		runHTTPServer(cfg, otelCfg, otelShutdown)
	default:
		logger.With(errKey, fmt.Errorf("invalid mode: %s", cfg.Mode)).Error("invalid mode (must be 'stdio' or 'http')")
		os.Exit(1)
	}
}

func newTokenExchangeClient(cfg Config, audience string) (*lfxv2.TokenExchangeClient, error) {
	subjectTokenType := cfg.MCPAPI.PublicURL
	if subjectTokenType == "" {
		subjectTokenType = fmt.Sprintf("http://%s:%d/mcp", cfg.HTTP.Host, cfg.HTTP.Port)
	}
	return lfxv2.NewTokenExchangeClient(lfxv2.TokenExchangeConfig{
		TokenEndpoint:             cfg.TokenEndpoint,
		ClientID:                  cfg.ClientID,
		ClientSecret:              cfg.ClientSecret,
		ClientAssertionSigningKey: cfg.ClientAssertionSigningKey,
		SubjectTokenType:          subjectTokenType,
		Audience:                  audience,
		// Wrap the token-exchange HTTP client with OTel tracing so token
		// fetches appear as child spans under the active request trace.
		HTTPClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: otelhttp.NewTransport(http.DefaultTransport),
		},
	})
}

func validateSuites(cfg Config) error {
	if len(cfg.Suites) > 0 && cfg.Mode != "stdio" {
		return fmt.Errorf("suites is only supported in stdio mode; in HTTP mode each request selects its suites")
	}
	return nil
}

// stdioSuites reads the suites setting with the rules a request's suites
// follow (tools.ParseSuites), so a name means the same in both modes.
func stdioSuites(cfg Config) map[string]bool {
	return tools.ParseSuites(url.Values{tools.SuitesQueryParam: {strings.Join(cfg.Suites, ",")}}, nil)
}

// newStdioServer is the server of a stdio process: no caller token, and the
// suites of the suites setting.
func newStdioServer(cfg Config, serviceName string) *mcp.Server {
	return newServerWithSuites(cfg, serviceName, nil, stdioSuites(cfg))
}

func validateInsightsToken(cfg Config) error {
	if cfg.InsightsToken == "" {
		return nil
	}
	if cfg.Mode != "stdio" {
		return fmt.Errorf("insights_token is only supported in stdio mode")
	}
	if cfg.InsightsAPIURL == "" {
		return fmt.Errorf("insights_token needs insights_api_url")
	}
	return nil
}

// newInsightsTokenSource returns nil, nil when the Insights API is not
// configured. Stdio mode gets one only with insights_token: ADR-0027 leaves
// stdio callers out, since they have no signed-in person to exchange for.
func newInsightsTokenSource(cfg Config) (serviceapi.TokenSource, error) {
	if cfg.InsightsAPIURL == "" {
		return nil, nil
	}
	if cfg.InsightsToken != "" {
		if err := validateInsightsToken(cfg); err != nil {
			return nil, err
		}
		return serviceapi.NewStaticTokenSource(cfg.InsightsToken)
	}
	if cfg.Mode != "http" || cfg.InsightsAPIAudience == "" {
		return nil, nil
	}
	if cfg.TokenEndpoint == "" || cfg.ClientID == "" {
		return nil, fmt.Errorf("insights_api_audience needs token_endpoint and client_id for token exchange")
	}
	exchanger, err := newTokenExchangeClient(cfg, cfg.InsightsAPIAudience)
	if err != nil {
		return nil, err
	}
	return lfxv2.NewUserTokenSource(exchanger)
}

const insightsRequestTimeout = 30 * time.Second

// newInsightsConfig returns nil, nil when the Insights API is not configured.
func newInsightsConfig(cfg Config, debugLogger *slog.Logger) (*tools.InsightsConfig, error) {
	tokens, err := newInsightsTokenSource(cfg)
	if err != nil || tokens == nil {
		return nil, err
	}
	client, err := serviceapi.NewClient(serviceapi.Config{
		BaseURL:     strings.TrimSuffix(cfg.InsightsAPIURL, "/") + tools.InsightsAPIVersionPath,
		TokenSource: tokens,
		HTTPClient: &http.Client{
			Timeout:   insightsRequestTimeout,
			Transport: otelhttp.NewTransport(http.DefaultTransport),
		},
		DebugLogger: debugLogger,
	})
	if err != nil {
		return nil, err
	}
	return &tools.InsightsConfig{
		APIURL:     cfg.InsightsAPIURL,
		Client:     client,
		LocalToken: cfg.InsightsToken != "",
	}, nil
}

// accountLookupWired reports whether the server connects the LF account
// tools to the platform message bus: it has a bus address, and it is not an
// HTTP server without auth servers. Such a server verifies no caller, so the
// tools are registered for none of its callers (tools.IsStaffClaimCaller)
// and the bus is not used at all.
func accountLookupWired(cfg Config) bool {
	if cfg.NATSURL == "" {
		return false
	}
	return cfg.Mode != "http" || len(cfg.MCPAPI.AuthServers) > 0
}

// mcpOTelMiddleware creates middleware that instruments all MCP method calls with
// OpenTelemetry span attributes (per the MCP semconv spec) and structured logging;
// successful completions are logged at DEBUG, as they are observable via APM spans
// without needing to appear in the structured log stream.
func mcpOTelMiddleware(serverLogger *slog.Logger, serviceName string) mcp.Middleware {
	// Instantiate the tracer once; reused across all calls.
	// For HTTP requests this starts a child of the otelhttp server span.
	// For stdio requests (no HTTP layer) this starts a new root span, giving
	// stdio the same tracing coverage as HTTP without any extra setup.
	tracer := otel.Tracer(serviceName)

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			start := time.Now()
			sessionID := req.GetSession().ID()

			// Start a dedicated MCP span. For HTTP, the otelhttp server span is
			// already in ctx so this becomes a child; for stdio there is no
			// parent and a fresh root span is created instead.
			// Build the span name following the MCP semconv format:
			// "{mcp.method.name} {target}" where target is gen_ai.tool.name
			// when available, otherwise just use the method name.
			// See: https://opentelemetry.io/docs/specs/semconv/gen-ai/mcp/#server
			spanName := method
			if method == "tools/call" {
				if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && params.Name != "" {
					spanName = method + " " + params.Name
				}
			}
			ctx, span := tracer.Start(ctx, spanName, trace.WithSpanKind(trace.SpanKindServer))
			defer span.End()

			// Bind mcp.session.id and mcp.method.name onto a child logger and
			// store it in context so every tool handler that calls
			// newToolLogger(ctx, req) automatically inherits both fields on all
			// log records.
			callLogger := serverLogger.With("mcp.session.id", sessionID, "mcp.method.name", method)

			// Bind username to the logger and span if available in TokenInfo.
			extra := req.GetExtra()
			if extra != nil && extra.TokenInfo != nil {
				if username, ok := extra.TokenInfo.Extra["username"].(string); ok && username != "" {
					callLogger = callLogger.With("username", username)
					span.SetAttributes(semconv.EnduserID(username))
				}
			}

			ctx = tools.WithLogger(ctx, callLogger)

			// Tag the MCP span with semconv attributes per
			// https://opentelemetry.io/docs/specs/semconv/gen-ai/mcp/ so APM
			// can filter and group by method and session without parsing logs.
			span.SetAttributes(
				mcpMethodNameKey.String(method),
				mcpSessionIDKey.String(sessionID),
			)

			// network.transport: "pipe" for stdio (no HTTP headers), "tcp" for HTTP.
			// Per the MCP semconv spec, stdio maps to the "pipe" transport value.
			if extra != nil && extra.Header != nil {
				span.SetAttributes(semconv.NetworkTransportTCP)
			} else {
				span.SetAttributes(semconv.NetworkTransportPipe)
			}

			// mcp.protocol.version: read the version the client advertised during
			// the initialize handshake and record it on the span (Recommended).
			if ss, ok := req.GetSession().(*mcp.ServerSession); ok {
				if initParams := ss.InitializeParams(); initParams != nil && initParams.ProtocolVersion != "" {
					span.SetAttributes(mcpProtocolVersionKey.String(initParams.ProtocolVersion))
				}
			}

			// For tools/call, add gen_ai.tool.name (Conditionally Required) and
			// gen_ai.operation.name = "execute_tool" (Recommended).
			if method == "tools/call" {
				if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && params.Name != "" {
					span.SetAttributes(
						genAIToolNameKey.String(params.Name),
						genAIOperationExecTool,
					)
				}
			}

			// Call the actual handler.
			result, err := next(ctx, method, req)

			// Set error.type on the span when the call fails (Conditionally Required).
			// The SDK converts regular tool errors into IsError=true results, so err
			// here is only non-nil for protocol-level failures (e.g. unknown tool name).
			if err != nil {
				span.SetAttributes(semconv.ErrorTypeKey.String(err.Error()))
			} else if method == "tools/call" {
				if toolResult, ok := result.(*mcp.CallToolResult); ok && toolResult != nil && toolResult.IsError {
					span.SetAttributes(semconv.ErrorTypeKey.String("tool_error"))
				}
			}

			// Log completion.
			duration := time.Since(start)
			if err != nil {
				callLogger.WarnContext(ctx, "mcp method call failed",
					"duration_ms", duration.Milliseconds(),
					"error", err,
				)
			} else {
				// DEBUG only: successful calls are observable via APM spans.
				callLogger.DebugContext(ctx, "mcp method call completed",
					"duration_ms", duration.Milliseconds(),
				)
			}

			return result, err
		}
	}
}

// resolveScopes derives canRead/canManage for callerToken, applying the
// scope-blind-client fallback (see tools.IsScopeBlindClient) when the token
// carries no MCP scope at all. A nil callerToken (stdio mode) grants both.
func resolveScopes(cfg Config, callerToken *auth.TokenInfo) (canRead, canManage bool) {
	var callerScopes []string
	if callerToken != nil {
		callerScopes = callerToken.Scopes
	}
	canManage = callerToken == nil || tools.HasAnyScope(callerScopes, []string{tools.ScopeManage})
	canRead = callerToken == nil || canManage || tools.HasAnyScope(callerScopes, []string{tools.ScopeRead})

	if !canRead {
		if clientID := tools.ClientID(callerToken); tools.IsScopeBlindClient(clientID) {
			advertised := cfg.MCPAPI.Scopes
			if len(advertised) == 0 {
				advertised = tools.DefaultScopes()
			}
			canManage = tools.HasAnyScope(advertised, []string{tools.ScopeManage})
			canRead = canManage || tools.HasAnyScope(advertised, []string{tools.ScopeRead})
		}
	}

	return canRead, canManage
}

// requireManageScopeHTTP returns middleware that enforces manage:all on
// tools/call requests targeting a tool in tools.ManageScopeTools. It inspects
// the JSON-RPC method/tool name in the request body — a single request or a
// batch (array) of requests, since go-sdk v1.7.0 still accepts batches for
// protocol versions negotiated below 2025-06-18 — and, when the caller lacks
// manage:all, responds with HTTP 403 and a
// WWW-Authenticate: Bearer error="insufficient_scope" challenge per the MCP
// authorization spec, instead of invoking the MCP handler. It must run after
// bearer-token verification, so auth.TokenInfoFromContext reflects the
// caller. The body is capped at mcp.DefaultMaxRequestBodyBytes, matching the
// limit the downstream handler itself enforces, so a caller cannot force an
// unbounded read here before that limit would otherwise apply. Requests
// that aren't a gated tools/call pass through unchanged, with the body
// restored for the next handler.
func requireManageScopeHTTP(cfg Config, resourceMetadataURL string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}

		// Match the SDK's own request-body limit so a caller cannot force an
		// unbounded read here before the downstream handler ever applies it.
		limited := http.MaxBytesReader(w, r.Body, mcp.DefaultMaxRequestBodyBytes)
		body, err := io.ReadAll(limited)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			// Fail closed: a partially-read body would let this pre-parser
			// inspect one prefix while the downstream SDK sees another.
			// Mirror the v1.8.0 streamable handler's own behavior for this
			// case rather than forwarding the truncated body to next.
			http.Error(w, "failed to read request body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		names, ok := manageScopeToolCallNames(body)
		if !ok || len(names) == 0 {
			next.ServeHTTP(w, r)
			return
		}

		if _, canManage := resolveScopes(cfg, auth.TokenInfoFromContext(r.Context())); canManage {
			next.ServeHTTP(w, r)
			return
		}

		desc := fmt.Sprintf("%s requires the %s scope, which your current session does not have",
			names[0], tools.ScopeManage)
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(
			`Bearer error="insufficient_scope", scope="%s", resource_metadata="%s", error_description="%s"`,
			tools.ScopeManage, resourceMetadataURL, desc,
		))
		w.WriteHeader(http.StatusForbidden)
	})
}

// manageScopeToolCallNames parses body as either a single JSON-RPC request or
// a batch (array) of requests — go-sdk v1.7.0 still accepts batches for
// protocol versions negotiated below 2025-06-18 — and returns the original
// (un-canonicalized) name of every tools/call target found that requires
// manage:all. ok is false only when body isn't valid JSON in either shape; an
// empty, non-nil slice means the body parsed but named no gated tool.
func manageScopeToolCallNames(body []byte) (names []string, ok bool) {
	var single json.RawMessage
	if err := json.Unmarshal(body, &single); err != nil {
		return nil, false
	}

	var batch []json.RawMessage
	if err := json.Unmarshal(body, &batch); err != nil {
		batch = []json.RawMessage{single}
	}

	for _, raw := range batch {
		var msg struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil || msg.Method != "tools/call" || msg.Params.Name == "" {
			continue
		}

		// Group-mode aliases (create_group, etc.) map to canonical
		// committee-mode names in ManageScopeTools.
		name := msg.Params.Name
		if canonical, ok := groupToCommitteeToolNames[name]; ok {
			name = canonical
		}
		if tools.ManageScopeTools[name] {
			names = append(names, msg.Params.Name)
		}
	}

	return names, true
}

// newServer creates and configures a new MCP server with registered tools.
//
// callerToken, when non-nil, restricts which tools are registered to those
// the caller is authorized to invoke based on their JWT scopes and custom
// claims. A nil value (stdio mode / no auth) registers all enabled tools
// without restriction.
//
// It selects no tool suite, so no tool in a suite is registered.
func newServer(cfg Config, serviceName string, callerToken *auth.TokenInfo) *mcp.Server {
	return newServerWithSuites(cfg, serviceName, callerToken, nil)
}

// newServerWithSuites is newServer for a request that selects the tool
// suites named in suites (tools.ParseSuites). A tool in a suite is
// registered only when its suite is selected, and then only if every other
// check below passes; a tool in no suite is registered exactly as without
// suites.
func newServerWithSuites(cfg Config, serviceName string, callerToken *auth.TokenInfo, suites map[string]bool) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "lfx-mcp-server",
		Version: Version,
	}, &mcp.ServerOptions{
		Logger:      logger,
		SchemaCache: schemaCache,
		// The SDK defaults to advertising the Logging capability (client-side
		// logging via logging/setLevel and notifications/message) whenever
		// ServerOptions.Capabilities is nil. That feature is deprecated as of
		// MCP protocol version 2026-07-28 (SEP-2577) and we do not implement
		// it — tools log to stderr/OTel via newToolLogger instead — so set
		// Capabilities explicitly to omit it. ToolCapabilities.ListChanged is
		// still added automatically below because tools are registered.
		Capabilities: &mcp.ServerCapabilities{},
	})

	// Add middleware for OTel instrumentation and logging of all MCP method calls.
	server.AddReceivingMiddleware(mcpOTelMiddleware(logger, serviceName))

	// Determine which scope classes and custom claims the caller holds.
	// A nil callerToken means no auth (stdio mode) — register everything.
	canRead, _ := resolveScopes(cfg, callerToken)
	if callerToken != nil && !canRead {
		if clientID := tools.ClientID(callerToken); tools.IsScopeBlindClient(clientID) {
			// newServer runs per request, so this is logged at debug to avoid
			// repeating a condition that is constant for the client.
			logger.With("client_id", clientID).Debug("client requested no MCP scopes; granting the advertised scopes")
		}
	}

	// Machine (client-credentials/M2M) callers never carry the lf_staff claim,
	// since Auth0 does not run post-login Actions for that grant type. Access
	// to the LFX MCP API is already restricted to a small set of trusted
	// server-side clients via their client_grant, so treat any M2M caller as
	// staff-equivalent for tool registration purposes.
	isStaff := tools.IsStaffCaller(callerToken)

	// The staff-claim-only tools return data about any LF account, so they
	// take the lf_staff claim itself: a signed-in person, never a machine
	// account or an API key. A request with no token passes only in stdio
	// mode, which runs for the person who started it.
	isStaffClaim := tools.IsStaffClaimCaller(callerToken, cfg.Mode == "stdio")

	// People data for callers without full view follows what LFX Self Serve
	// shows them on screen. The decision is taken once here, from the same
	// token that drives registration, and handed to handlers through the
	// context (the tools.WithLogger pattern); handlers reached without the
	// flag behave as if it were false.
	fullView := tools.IsFullViewCaller(callerToken)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			return next(tools.WithFullView(ctx, fullView), method, req)
		}
	})

	// manage:all is enforced at the HTTP layer (requireManageScopeHTTP), not
	// here: write tools are registered below for every caller holding at
	// least read:all so clients can discover them before completing an OAuth
	// step-up.

	// Register tools based on configuration and caller scopes.
	enabledTools := make(map[string]bool)
	for _, tool := range cfg.Tools {
		name := strings.TrimSpace(tool)
		// Normalize group-mode names to committee-mode so registration logic only
		// needs to check committee-mode keys regardless of which form was in config.
		if canonical, ok := groupToCommitteeToolNames[name]; ok {
			name = canonical
		}
		enabledTools[name] = true
	}

	// A tool in a suite (tools.ToolSuites) stays enabled only when the
	// request selects its suite. This only ever removes tools: the checks
	// below still decide every tool that remains.
	for name := range enabledTools {
		if suite, ok := tools.ToolSuites[name]; ok && !suites[suite] {
			delete(enabledTools, name)
		}
	}

	if enabledTools["user_info"] && canRead {
		tools.RegisterUserInfo(server)
	}
	if enabledTools["search_projects"] && canRead {
		tools.RegisterSearchProjects(server)
	}
	if enabledTools["get_project"] && canRead {
		tools.RegisterGetProject(server)
	}
	if enabledTools["search_committees"] && canRead {
		tools.RegisterSearchCommittees(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["get_committee"] && canRead {
		tools.RegisterGetCommittee(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["get_committee_member"] && canRead {
		tools.RegisterGetCommitteeMember(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["search_committee_members"] && canRead {
		tools.RegisterSearchCommitteeMembers(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["create_committee"] && canRead {
		tools.RegisterCreateCommittee(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["update_committee"] && canRead {
		tools.RegisterUpdateCommittee(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["update_committee_settings"] && canRead {
		tools.RegisterUpdateCommitteeSettings(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["delete_committee"] && canRead {
		tools.RegisterDeleteCommittee(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["create_committee_member"] && canRead {
		tools.RegisterCreateCommitteeMember(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["update_committee_member"] && canRead {
		tools.RegisterUpdateCommitteeMember(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["delete_committee_member"] && canRead {
		tools.RegisterDeleteCommitteeMember(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["get_mailing_list_service"] && canRead {
		tools.RegisterGetMailingListService(server)
	}
	if enabledTools["get_mailing_list"] && canRead {
		tools.RegisterGetMailingList(server)
	}
	if enabledTools["get_mailing_list_member"] && canRead {
		tools.RegisterGetMailingListMember(server)
	}
	if enabledTools["search_mailing_lists"] && canRead {
		tools.RegisterSearchMailingLists(server)
	}
	if enabledTools["search_mailing_list_members"] && canRead {
		tools.RegisterSearchMailingListMembers(server)
	}
	if enabledTools["search_members"] && canRead {
		tools.RegisterSearchMembers(server)
	}
	if enabledTools["get_member_membership"] && canRead {
		tools.RegisterGetMemberMembership(server)
	}
	if enabledTools["get_membership_key_contacts"] && canRead {
		tools.RegisterGetMembershipKeyContacts(server)
	}
	if enabledTools["get_membership_key_contact"] && canRead {
		tools.RegisterGetMembershipKeyContact(server)
	}
	if enabledTools["create_membership_key_contact"] && canRead {
		tools.RegisterCreateMembershipKeyContact(server)
	}
	if enabledTools["update_membership_key_contact"] && canRead {
		tools.RegisterUpdateMembershipKeyContact(server)
	}
	if enabledTools["delete_membership_key_contact"] && canRead {
		tools.RegisterDeleteMembershipKeyContact(server)
	}
	if enabledTools["search_meetings"] && canRead {
		tools.RegisterSearchMeetings(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["get_meeting"] && canRead {
		tools.RegisterGetMeeting(server)
	}
	if enabledTools["create_meeting"] && canRead {
		tools.RegisterCreateMeeting(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["update_meeting"] && canRead {
		tools.RegisterUpdateMeeting(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["delete_meeting"] && canRead {
		tools.RegisterDeleteMeeting(server)
	}
	if enabledTools["add_meeting_registrant"] && canRead {
		tools.RegisterAddMeetingRegistrant(server)
	}
	if enabledTools["search_meeting_registrants"] && canRead {
		tools.RegisterSearchMeetingRegistrants(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["get_meeting_registrant"] && canRead {
		tools.RegisterGetMeetingRegistrant(server)
	}
	if enabledTools["search_past_meeting_participants"] && canRead {
		tools.RegisterSearchPastMeetingParticipants(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["get_past_meeting_participant"] && canRead {
		tools.RegisterGetPastMeetingParticipant(server)
	}
	if enabledTools["search_past_meeting_summaries"] && canRead {
		tools.RegisterSearchPastMeetingSummaries(server)
	}
	if enabledTools["get_past_meeting_summary"] && canRead {
		tools.RegisterGetPastMeetingSummary(server)
	}
	if enabledTools["search_past_meetings"] && canRead {
		tools.RegisterSearchPastMeetings(server, cfg.CommitteesAsGroups)
	}
	if enabledTools["get_past_meeting"] && canRead {
		tools.RegisterGetPastMeeting(server)
	}
	if enabledTools["search_meeting_attachments"] && canRead {
		tools.RegisterSearchMeetingAttachments(server)
	}
	if enabledTools["search_b2b_orgs"] && canRead {
		tools.RegisterSearchB2bOrgs(server)
	}

	// TOOLS-1 (LFXV2-2891) tools. Registered under canRead, not isStaff: they
	// carry the caller's own visibility through the exchanged token.
	if enabledTools["count_lfx_resources"] && canRead {
		tools.RegisterCountLFXResources(server)
	}
	if enabledTools["get_org_committee_seats"] && canRead {
		tools.RegisterGetOrgCommitteeSeats(server)
	}
	if enabledTools["audit_committee_coverage"] && canRead {
		tools.RegisterAuditCommitteeCoverage(server)
	}

	// Service API tools.
	// TODO: uncomment when guided onboarding flow is ready.
	// if enabledTools["list_membership_actions"] && canManage {
	// 	tools.RegisterListMembershipActions(server)
	// }
	if enabledTools["list_discord_roles"] && canRead {
		tools.RegisterListDiscordRoles(server)
	}
	if enabledTools["find_discord_role"] && canRead {
		tools.RegisterFindDiscordRole(server)
	}
	if enabledTools["find_discord_user"] && canRead {
		tools.RegisterFindDiscordUser(server)
	}
	if enabledTools["check_discord_user_role"] && canRead {
		tools.RegisterCheckDiscordUserRole(server)
	}
	if enabledTools["assign_discord_role"] && canRead {
		tools.RegisterAssignDiscordRole(server)
	}
	if enabledTools["list_email_templates"] && canRead {
		tools.RegisterListEmailTemplates(server)
	}
	if enabledTools["send_email"] && canRead {
		tools.RegisterSendEmail(server)
	}
	// explore_lfx_insights serves its cached spec without asking upstream who
	// the caller is, so this gate is what keeps both Insights tools from
	// callers with no signed-in person behind the token. The one exception is
	// a developer running stdio with their own insights_token, who is the
	// person behind every call. The mode check repeats the startup refusal of
	// insights_token in HTTP mode. The gate is decided before the guidance
	// tools, whose routing to Insights is served only when query_lfx_insights
	// is listed.
	insightsLocalCaller := cfg.Mode == "stdio" && tools.IsInsightsLocalCaller(callerToken)
	insightsCaller := canRead && (tools.IsSignedInPersonCaller(callerToken) || insightsLocalCaller) && tools.InsightsConfigured()
	listsInsightsQuery := insightsCaller && enabledTools["query_lfx_insights"]

	if enabledTools["query_lfx_lens"] && canRead && isStaff {
		tools.RegisterQueryLFXLens(server)
	}
	// Each semantic layer tool honours its own name in LFXMCP_TOOLS. They are
	// intended to be enabled together — each description points at the other —
	// but gating both on one name made the other name select nothing.
	if enabledTools["explore_lfx_semantic_layer"] && canRead && isStaff {
		tools.RegisterExploreSemanticLayer(server)
	}
	if enabledTools["query_lfx_semantic_layer"] && canRead && isStaff {
		tools.RegisterQuerySemanticLayer(server)
	}
	// Not in defaultTools: the recipes it runs live in the Lens service's
	// standard-metric endpoint, so prod enables this by name only once that
	// endpoint is live.
	if enabledTools["query_lfx_standard_metrics"] && canRead && isStaff {
		tools.RegisterStandardMetrics(server)
	}
	// Not in defaultTools: backed by Lens's /lfx-lens/social-listening/*
	// endpoints, so prod enables them by name once those endpoints are live.
	if enabledTools["search_social_listening_mentions"] && canRead && isStaff {
		tools.RegisterSearchSocialListeningMentions(server)
	}
	if enabledTools["get_social_listening_analytics"] && canRead && isStaff {
		tools.RegisterGetSocialListeningAnalytics(server)
	}
	// Guidance tools carry the query doctrine as tool results (no byte budget)
	// and are gated exactly like the tools they document — staff-only, one
	// name per audience so a deployment enables exactly the guidance its
	// callers need. The semantic layer guidance is in defaultTools because
	// the explore/query/lens descriptions route models to it; the standard
	// metrics guidance ships alongside the standard metrics tool by name.
	if enabledTools["read_lfx_semantic_layer_guidance"] && canRead && isStaff {
		tools.RegisterSemanticLayerGuidance(server, listsInsightsQuery)
	}
	if enabledTools["read_lfx_standard_metrics_guidance"] && canRead && isStaff {
		tools.RegisterStandardMetricsGuidance(server, listsInsightsQuery)
	}

	// LF account tools: staff-claim-only. The branches do not look at the
	// configuration: without a message bus address the tools are registered
	// and answer "not configured", as the Lens tools do.
	if enabledTools["get_lf_account"] && canRead && isStaffClaim {
		tools.RegisterGetLFAccount(server)
	}
	if enabledTools["search_lf_accounts"] && canRead && isStaffClaim {
		tools.RegisterSearchLFAccounts(server)
	}

	if insightsCaller {
		if listsInsightsQuery {
			tools.RegisterQueryLFXInsights(server)
		}
		if enabledTools["explore_lfx_insights"] {
			tools.RegisterExploreLFXInsights(server)
		}
	}

	return server
}

func runStdioServer(cfg Config, otelCfg localOtel.Config, otelShutdown func(context.Context) error) {
	ctx := context.Background()

	// When a static LFX token is configured, peek its exp claim (without
	// verifying the signature — no authorization decision is ever made from
	// this unverified peek; the LFX API itself independently verifies and
	// authorizes every call) so we can fail fast on an already-expired token
	// instead of getting a confusing 401 on the first tool call.
	//
	// The derived context's deadline is set to the token's exact expiry, not
	// some earlier buffer: an outer loop (e.g. a wrapper script restarting
	// this process) is expected to re-run `lfx auth token` and pass a fresh
	// token on each restart. Cutting the deadline short would desynchronize
	// this server's notion of "expired" from lfx-cli's own refresh logic,
	// causing premature restarts while lfx-cli still considers the token valid.
	if cfg.LFXToken != "" {
		exp, err := lfxauth.PeekExpiry(cfg.LFXToken)
		if err != nil {
			logger.With(errKey, err).Error("invalid lfx_token")
			os.Exit(1)
		}
		if !time.Now().Before(exp) {
			logger.With("expired_at", exp).Error("lfx_token is already expired")
			os.Exit(1)
		}

		// Warn (but don't fail startup) if the token's aud claim doesn't
		// appear to match the configured LFX API URL. Every downstream LFX
		// API call would otherwise fail with a confusing 401 that gives no
		// hint the token itself was for the wrong audience.
		if cfg.LFXAPIURL != "" {
			if aud, err := lfxauth.PeekAudience(cfg.LFXToken); err != nil {
				logger.With(errKey, err).Warn("could not read lfx_token audience")
			} else if !slices.Contains(aud, strings.TrimSuffix(cfg.LFXAPIURL, "/")) &&
				!slices.Contains(aud, strings.TrimSuffix(cfg.LFXAPIURL, "/")+"/") {
				logger.With("token_audience", aud, "lfx_api_url", cfg.LFXAPIURL).
					Warn("lfx_token audience does not appear to match lfx_api_url; LFX API calls may fail")
			}
		}

		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, exp)
		defer cancel()
		logger.With("expires_at", exp).Info("static lfx_token configured; server will stop when it expires")
	}

	// Create the MCP server. Pass nil token so all enabled tools are registered
	// without restriction (stdio has no MCP-level auth context; a static
	// lfx_token, if configured, authenticates LFX API calls directly and
	// carries no MCP scopes of its own).
	server := newStdioServer(cfg, otelCfg.ServiceName)

	// Run the server on stdio transport.
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
		if cfg.LFXToken != "" && errors.Is(err, context.DeadlineExceeded) {
			// Expected: the static token's deadline was reached. The SDK
			// itself already logs its own generic "server run cancelled"
			// message for the context cancellation; add a clearer one here
			// so operators (and supervisor loops) see why the server stopped.
			logger.Info("lfx_token expired (context deadline caught): stopping server")
		} else {
			logger.With(errKey, err).Error("server failed")
		}
		// Flush OTel spans before exiting. Use a fresh, timeout-bounded
		// context rather than ctx: ctx may already be past its deadline (or
		// otherwise cancelled) here, and an already-done context would make
		// the flush a no-op right when we need it to actually run.
		flushCtx, flushCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		if serr := otelShutdown(flushCtx); serr != nil {
			logger.Error("OpenTelemetry SDK shutdown failed", errKey, serr)
		}
		flushCancel()
		os.Exit(1)
	}

	// Flush OTel spans on clean exit. Same reasoning as above: use a fresh
	// context, not ctx, in case ctx's deadline was reached right as Run
	// returned without an error.
	flushCtx, flushCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer flushCancel()
	if err := otelShutdown(flushCtx); err != nil {
		logger.Error("OpenTelemetry SDK shutdown failed", errKey, err)
	}
}

// newRequestServer builds the server for one HTTP request: the caller's
// verified token, and the tool suites the request selects with the `suites`
// query parameter or the X-LFX-MCP-Suites header. A name that is no suite is
// ignored, so a URL that names a retired suite keeps working.
func newRequestServer(cfg Config, serviceName string, r *http.Request) *mcp.Server {
	suites := tools.ParseSuites(r.URL.Query(), r.Header)
	// The names come from the request, so they are not logged.
	for name := range suites {
		if !tools.IsKnownSuite(name) {
			logger.Debug("ignoring a tool suite name that no tool belongs to")
			break
		}
	}
	return newServerWithSuites(cfg, serviceName, auth.TokenInfoFromContext(r.Context()), suites)
}

func runHTTPServer(cfg Config, otelCfg localOtel.Config, otelShutdown func(context.Context) error) {
	// Create server factory function for stateless mode. Each incoming request
	// gets a fresh server with tools filtered to the caller's token (scopes and
	// custom claims) and to the tool suites the request selects.
	createServer := func(r *http.Request) *mcp.Server {
		return newRequestServer(cfg, otelCfg.ServiceName, r)
	}

	// Create streamable HTTP handler with stateless mode.
	handler := mcp.NewStreamableHTTPHandler(createServer, &mcp.StreamableHTTPOptions{
		Stateless: true,
		Logger:    logger,
	})

	// Setup HTTP server with handler mounted on /mcp.
	mux := http.NewServeMux()

	// Register health endpoints unconditionally so probes work without auth.
	mux.HandleFunc("/livez", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// Register expvar debug endpoint; restricted to loopback-only so it is
	// accessible via kubectl port-forward but blocked from ingress traffic.
	mux.Handle("/debug/vars", localhostOnly(expvar.Handler()))

	// TEMPORARY: build API-key verifier when credentials are configured.
	// Returns nil when no credentials are set, so the check is zero-cost in the common path.
	apiKeyVerifier := lfxauth.NewAPIKeyVerifier(cfg.APICredentials)
	if apiKeyVerifier != nil {
		logger.Info("static API-key authentication enabled (TEMPORARY)")
	}

	// Resolve the advertised scope set once. The same value is used for the
	// WWW-Authenticate challenge and the Protected Resource Metadata document
	// so the two can never drift.
	var scopesSupported []string
	if len(cfg.MCPAPI.AuthServers) > 0 {
		// Use defaults when no scopes are configured, then warn about entries the
		// server does not recognise. The list is returned unchanged.
		scopesSupported = cfg.MCPAPI.Scopes
		if len(scopesSupported) == 0 {
			scopesSupported = tools.DefaultScopes()
		}
		scopesSupported = tools.ValidateScopes(scopesSupported, logger.Warn)
	}

	// Apply auth middleware to the /mcp handler.
	var mcpHandler http.Handler = handler
	if len(cfg.MCPAPI.AuthServers) > 0 {
		// Use the public URL base for the resource metadata URL so that MCP clients
		// outside the cluster can reach it via the WWW-Authenticate header.
		resourceMetadataBase := cfg.MCPAPI.PublicURL
		if resourceMetadataBase == "" {
			resourceMetadataBase = fmt.Sprintf("http://%s:%d/mcp", cfg.HTTP.Host, cfg.HTTP.Port)
		}
		// Derive the well-known URL from the public MCP endpoint by replacing the path.
		resourceMetadataBaseURL, _ := url.Parse(resourceMetadataBase)
		resourceMetadataBaseURL.Path = "/.well-known/oauth-protected-resource"
		resourceMetadataURL := resourceMetadataBaseURL.String()

		// Determine the expected audience for JWT verification.
		audience := cfg.MCPAPI.PublicURL
		if audience == "" {
			audience = fmt.Sprintf("http://%s:%d/mcp", cfg.HTTP.Host, cfg.HTTP.Port)
		}

		// Create JWT verifier with JWKS caching.
		jwtVerifier, err := lfxauth.NewJWTVerifier(lfxauth.JWTVerifierConfig{
			AuthServers: cfg.MCPAPI.AuthServers,
			Audience:    audience,
			HTTPClient:  &http.Client{Timeout: 30 * time.Second},
		})
		if err != nil {
			logger.Error("failed to create JWT verifier", "error", err)
			os.Exit(1)
		}

		// Token verifier that:
		//  1. TEMPORARY: tries static API-key auth first when configured.
		//  2. Falls back to full JWT signature verification.
		verifyToken := func(ctx context.Context, tokenString string, _ *http.Request) (*auth.TokenInfo, error) {
			// TEMPORARY: check whether the bearer value is a static API key.
			if apiKeyVerifier != nil {
				if info, handled, err := apiKeyVerifier.VerifyAPIKey(ctx, tokenString); handled {
					if err != nil {
						logger.Debug("api key verification failed", errKey, err)
						return nil, err
					}
					return info, nil
				}
			}

			// Standard JWT verification path.
			token, err := jwtVerifier.VerifyToken(ctx, tokenString)
			if err != nil {
				if errors.Is(err, auth.ErrInvalidToken) {
					// Expected invalid/expired token: log at debug and return as-is
					// (jwt_verifier already wraps with auth.ErrInvalidToken).
					logger.Debug("token verification failed", errKey, err)
				} else {
					// Infrastructure or unexpected verification failure: log at error level.
					logger.Error("token verification failed", errKey, err)
				}
				return nil, err
			}

			// Extract subject (user ID).
			userID := token.Subject()
			if userID == "" {
				userID = "_anonymous"
			}

			// Store raw token and custom claims in Extra for use by tool handlers.
			// Also extract username for observability (span enduser.id, log field).
			extra := make(map[string]any)
			extra["raw_token"] = tokenString
			if username := lfxauth.ExtractUsername(token); username != "" {
				extra["username"] = username
			}

			// Flag machine (client-credentials/M2M) tokens once here so callers
			// don't need to re-derive it from the subject claim.
			if lfxauth.IsMachineToken(token) {
				extra[lfxauth.MachineAccountExtraKey] = true
			}

			// Extract lf_staff custom claim for service tool authorization (LFX Lens).
			if staffClaim, ok := token.Get(tools.ClaimLFStaff); ok {
				extra[tools.ClaimLFStaff] = staffClaim
			}

			// Extract the e-mail claim: people tools match the caller's own
			// registrant and participant records on it, as LFX Self Serve does.
			if emailClaim, ok := token.Get(tools.ClaimEmail); ok {
				if email, ok := emailClaim.(string); ok && email != "" {
					extra[tools.ClaimEmail] = email
				}
			}

			// Extract client_id to identify clients that ignore advertised scopes.
			if clientIDClaim, ok := token.Get(tools.ClaimClientID); ok {
				extra[tools.ClaimClientID] = clientIDClaim
			}

			return &auth.TokenInfo{
				UserID:     userID,
				Expiration: token.Expiration(),
				Scopes:     lfxauth.ExtractScopes(token),
				Extra:      extra,
			}, nil
		}

		authMiddleware := auth.RequireBearerToken(verifyToken, &auth.RequireBearerTokenOptions{
			ResourceMetadataURL: resourceMetadataURL,
		})
		// Note: RequireBearerTokenOptions.Scopes is deliberately left unset. The
		// SDK requires every listed scope to be present, which would reject valid
		// read:all-only tokens and bypass the OR/implication logic in
		// resolveScopes(). Read access gates tool registration in newServer();
		// manage:all is enforced per tools/call by requireManageScopeHTTP below,
		// which runs after authMiddleware so it can read the verified TokenInfo.
		mcpHandler = authMiddleware(requireManageScopeHTTP(cfg, resourceMetadataURL, handler))
		logger.Info("OAuth bearer token verification enabled for /mcp endpoint", "audience", audience)
	}

	mux.Handle("/mcp", mcpHandler)

	// Add Protected Resource Metadata endpoint if auth servers are configured.
	if len(cfg.MCPAPI.AuthServers) > 0 {
		// Ensure auth server URLs end with /.
		authServers := make([]string, len(cfg.MCPAPI.AuthServers))
		for i, server := range cfg.MCPAPI.AuthServers {
			authServers[i] = strings.TrimSuffix(server, "/") + "/"
		}

		// Determine resource URL (public URL takes precedence).
		resourceURL := cfg.MCPAPI.PublicURL
		if resourceURL == "" {
			resourceURL = fmt.Sprintf("http://%s:%d/mcp", cfg.HTTP.Host, cfg.HTTP.Port)
		}

		metadata := &oauthex.ProtectedResourceMetadata{
			Resource:             resourceURL,
			AuthorizationServers: authServers,
			ScopesSupported:      scopesSupported,
		}

		mux.Handle("/.well-known/oauth-protected-resource", auth.ProtectedResourceMetadataHandler(metadata))
		logger.With("url", fmt.Sprintf("http://%s:%d/.well-known/oauth-protected-resource", cfg.HTTP.Host, cfg.HTTP.Port)).Info("OAuth Protected Resource Metadata endpoint available")

		// Redirect buggy MCP clients to the *correct* PRM endpoint.
		redirectToPRM := func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/.well-known/oauth-protected-resource", http.StatusFound)
		}
		mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", redirectToPRM)
		mux.HandleFunc("/mcp/.well-known/oauth-protected-resource", redirectToPRM)
	}

	addr := fmt.Sprintf("%s:%d", cfg.HTTP.Host, cfg.HTTP.Port)

	// Wrap the mux with OTel instrumentation so every inbound HTTP request gets
	// a root span with W3C TraceContext propagation.
	// Health-check probes are excluded from tracing to avoid cluttering the
	// tracing backend with high-frequency, low-value spans.
	var rootHandler http.Handler = mux
	rootHandler = otelhttp.NewHandler(rootHandler, otelCfg.ServiceName,
		otelhttp.WithMessageEvents(otelhttp.ReadEvents, otelhttp.WriteEvents),
		otelhttp.WithFilter(func(r *http.Request) bool {
			return r.URL.Path != "/livez" && r.URL.Path != "/readyz"
		}),
	)

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           rootHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Setup graceful shutdown.
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	errCh := make(chan error, 1)

	// Start server in goroutine.
	go func() {
		logger.With("addr", addr).Info("Starting HTTP server")
		logger.With("url", fmt.Sprintf("http://%s/mcp", addr)).Info("MCP endpoint available")
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	// Wait for shutdown signal or server error.
	select {
	case <-shutdown:
		logger.Info("Shutting down HTTP server")
	case err := <-errCh:
		logger.With(errKey, err).Error("HTTP server failed")
	}

	// Attempt graceful shutdown, with its own fresh timeout context.
	drainCtx, drainCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer drainCancel()
	if err := httpServer.Shutdown(drainCtx); err != nil {
		logger.With(errKey, err).Error("Server shutdown failed")
		// Flush OTel spans before exiting, using its own fresh timeout context
		// so a slow/expired drain doesn't also starve the telemetry flush.
		otelCtx, otelCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer otelCancel()
		if serr := otelShutdown(otelCtx); serr != nil {
			logger.Error("OpenTelemetry SDK shutdown failed", errKey, serr)
		}
		os.Exit(1)
	}

	// Flush pending OTel spans before the process exits, with its own fresh
	// timeout context independent of the drain above.
	otelCtx, otelCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer otelCancel()
	if err := otelShutdown(otelCtx); err != nil {
		logger.Error("OpenTelemetry SDK shutdown failed", errKey, err)
	}

	logger.Info("HTTP server stopped")
}

// localhostOnly wraps h and returns 403 Forbidden for any request whose remote
// address is not the IPv4 or IPv6 loopback address. This allows the handler to
// be reached via kubectl port-forward (which arrives as 127.0.0.1) while
// blocking traffic that originates from the ingress or other cluster sources.
func localhostOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}
