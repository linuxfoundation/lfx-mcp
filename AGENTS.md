# AGENTS.md

> **Note:** `CLAUDE.md` is a symlink to this file. Only `AGENTS.md` needs to be edited; changes are automatically reflected in `CLAUDE.md`.

This file provides essential information for AI agents working on the LFX MCP Server codebase. It focuses on development workflows, architecture understanding, and build processes needed for making code changes.

## Repository Overview

The LFX MCP Server is a Model Context Protocol (MCP) implementation that provides tools and resources for interacting with the Linux Foundation's LFX platform. It's built using the official Go SDK for MCP and follows a clean, extensible architecture.

### Key Technologies

- **Language**: Go (see `go.mod` for the minimum required version)
- **Protocol**: Model Context Protocol (MCP) 2024-11-05
- **SDK**: Official MCP Go SDK (see `go.mod` for version)
- **Transport**: JSON-RPC 2.0 over stdio and Streamable HTTP
- **Schema**: Automatic JSON schema generation via struct tags

## Architecture Overview

The service follows a simple, clean architecture pattern optimized for MCP tool development:

```text
lfx-mcp/
├── cmd/
│   └── lfx-mcp-server/     # Main application entry point
├── internal/
│   ├── auth/               # JWT and API-key verification
│   ├── authsvc/            # Platform message bus (NATS) client: LFX auth service and v1 sync helper lookups
│   ├── lfxv2/              # LFX V2 API client
│   ├── otel/               # OpenTelemetry instrumentation
│   ├── serviceapi/         # Shared service API helpers
│   └── tools/              # MCP tool implementations
├── charts/                 # Helm chart for Kubernetes deployment
├── scripts/                # Test and utility scripts
├── bin/                    # Built binaries (gitignored)
├── go.mod                  # Go module definition
├── Makefile                # Build automation
├── README.md               # User documentation
└── AGENTS.md               # This file (AI agent guidelines)
```

### Data Flow
```text
Client (Claude, etc.) → JSON-RPC 2.0 → stdio transport → MCP Server → Tool Handler → Response
```

### Key Design Principles

1. **Simplicity**: Minimal abstraction layers using the official MCP Go SDK
2. **Extensibility**: Easy to add new tools through `mcp.AddTool` and `newServer` scope gating
3. **Type Safety**: Strong typing with automatic schema generation
4. **Testability**: Simple stdio testing via JSON-RPC messages
5. **Observability**: Structured JSON logging with optional debug mode

### Multi-Pod Scaling (Stateless Architecture)

The HTTP server is designed to run across multiple pods without coordination:

- **`Stateless: true`** is set on `StreamableHTTPHandler` (`main.go`). This instructs the SDK to skip session-ID validation and use a temporary session per request, so any pod can handle any request.
- **Per-request server factory**: `newServer()` is called for each incoming HTTP request, so no MCP-level state accumulates across requests.
- **`SchemaCache`**: A package-level `schemaCache` is shared across per-request server instances. This avoids re-running reflection-based JSON schema generation for every request — schemas are computed on first use and then reused across subsequent requests in the same pod.
- **Streamable HTTP vs. old SSE transport**: Responses may use SSE framing (`text/event-stream`) within a single request/response cycle. This is not the deprecated long-lived SSE transport, so no connection affinity is needed between requests.
- **No sticky sessions required**: Because all state is either per-request or independently cached per pod, round-robin load balancing works without Kubernetes session affinity.
- **In-memory caches are all safe**: Token exchange, slug resolver, client credentials, and JWKS caches are performance-only; each pod warms independently and misses trigger upstream re-fetches.
- **One message bus connection per pod, requests only**: when `LFXMCP_NATS_URL` is set, each pod holds one connection to the platform message bus (`internal/authsvc`). It only sends requests: no subscription, no consumer and no state, so pods stay interchangeable. The bus is never a start-up dependency (see [The platform message bus](#the-platform-message-bus)).

**Stateless mode limitation**: The server cannot make client callbacks (e.g., `ListRoots`, `CreateMessage`, `Elicit`) in stateless mode. We do not use any of these currently. If sampling or elicitation features are ever needed, stateless mode would need to be reconsidered.

**Reference**: [SDK distributed example](https://github.com/modelcontextprotocol/go-sdk/tree/main/examples/server/distributed) — uses the same `Stateless: true` + per-request factory + round-robin pattern.

## Development Workflow

### Prerequisites

```bash
# Verify Go is installed at or above the version in go.mod.
go version
```

> **Note:** Stdio mode has no MCP-level OAuth context, so LFX data tools (and `user_info`) need a bearer token supplied directly via `-lfx_token`/`LFXMCP_LFX_TOKEN` (e.g. from `lfx auth token`; see README's "Local (stdio) mode" section) to authenticate.

### Common Development Tasks

#### 1. Build the Server

```bash
make build
# or directly: go build -ldflags="-s -w" -o bin/lfx-mcp-server ./cmd/lfx-mcp-server
```

#### 2. Run Tests

```bash
# Integration tests
./scripts/test_server.sh

# Integration tests with debug logging
./scripts/test_server.sh --debug

# Manual testing
make run  # Starts server in stdio mode

# Manual testing with debug logging
./bin/lfx-mcp-server -debug
```

#### 3. Code Quality Checks

```bash
make fmt     # Format code
make vet     # Run go vet
make lint    # Run golangci-lint (if installed)
make check   # Run all checks
```

#### 4. Clean Build Artifacts

```bash
make clean
```

## Logging

The server has two separate logging systems:

### 1. Server-Side Logging (for operators)

Uses Go's standard `slog` package for operational logs. These logs are written to stdout (HTTP mode) or stderr (stdio mode).

**Configuration:**

- **Format**: JSON (always)
- **Output**: stdout (HTTP mode) or stderr (stdio mode)
- **Default Level**: INFO
- **Debug Mode**: Enabled via `-debug` flag or `LFXMCP_DEBUG=true` environment variable

**Enable debug logging:**

```bash
# Via command-line flag
./bin/lfx-mcp-server -debug

# Via environment variable
LFXMCP_DEBUG=true ./bin/lfx-mcp-server

# Both work in HTTP mode too
./bin/lfx-mcp-server -mode=http -debug
```

### 2. Tool-level logging

Tool handlers call `newToolLogger(ctx, req)` (`internal/tools/helpers.go`) to
get a logger with `mcp.session.id`/`mcp.method.name` pre-bound. It writes to
the same server-side sink as operational logs (stdout/stderr, JSON) — there is
no MCP client-side logging channel. The MCP Logging capability
(`logging/setLevel`, `notifications/message`) is deprecated as of protocol
version 2026-07-28 (SEP-2577), and the server does not advertise or implement
it: `newServer()` sets `ServerOptions.Capabilities` explicitly so the SDK's
default Logging capability is omitted. Tool authors debugging a specific call
should rely on the structured server logs (correlate via `mcp.session.id`) or
OpenTelemetry spans, not a client-visible log stream.

### Server Log Structure

Server-side logs are emitted as JSON objects:

```json
{"time":"2024-01-15T10:30:45.123Z","level":"INFO","msg":"Starting HTTP server","addr":"127.0.0.1:8080"}
{"time":"2024-01-15T10:30:45.456Z","level":"ERROR","msg":"server failed","error":"connection refused"}
```

With debug logging enabled, source information is included:

```json
{"time":"2024-01-15T10:30:45.789Z","level":"DEBUG","source":{"file":"main.go","line":150},"msg":"processing request"}
```

### Using Server Logger

The server logger is initialized in `main.go` and set as the default slog logger. Use it for operational logging:

```go
import "log/slog"

// Info level
slog.Info("operation completed", "key", "value")

// Error level with structured fields
slog.Error("operation failed", "error", err, "context", "additional info")

// Debug level (only shown when debug mode is enabled)
slog.Debug("detailed diagnostic", "request_id", reqID)

// Using logger with context
logger.With("component", "tool_handler").Info("processing tool call")
```

### Error Logging Convention

```go
const errKey = "error"

// Server-side error logging
logger.With(errKey, err).Error("operation failed")

// MCP client error logging (in tools)
mcpLogger.Error("tool operation failed", "error", err)
```

**Recommendation**: Use MCP client logging in tools for visibility to end users, and server-side logging for operational concerns.

## Adding New Tools

The MCP Go SDK provides a simple pattern for adding tools. Tools are implemented in the `internal/tools` package and registered with the server. Each `Register<ToolName>` function calls `mcp.AddTool` directly. Scope enforcement is split between registration time and call time in `newServer()` (see below) — only the staff-only, staff-claim-only and signed-in-only tools are ever absent from `tools/list`; read and write tools are always registered for an authenticated caller, and write tools additionally enforce `manage:all` at call time.

### Scope Enforcement

Two scope constants are defined in `internal/tools/scopes.go`:

| Constant      | Value        | Used for                                            |
|---------------|--------------|-----------------------------------------------------|
| `ScopeRead`   | `read:all`   | Tools with `ReadOnlyHint: true`                     |
| `ScopeManage` | `manage:all` | Tools where `ReadOnlyHint` is `false` (the default) |

`newServer()` computes two booleans from the caller's JWT scopes:

- `canManage` — true when the token holds `manage:all`.
- `canRead` — true when `canManage` is true **or** the token holds `read:all`. A `manage:all` token implicitly has read access.

Registration and enforcement then diverge by tool class:

- **Read tools** are registered when `canRead`, and scope enforcement ends there — there is nothing further about scopes to check at call time. (The people tools additionally shape their *results* per caller in the handler; see [People data for non-staff callers](#people-data-for-non-staff-callers). That is not a second authorization gate: it never widens what a tool returns.)
- **Write tools** (listed in `tools.ManageScopeTools`) are *also* registered when `canRead` — not gated on `canManage` — so a read-only caller can still discover the tool and its input schema. `manage:all` is enforced at the HTTP layer instead, by `requireManageScopeHTTP` in `main.go`: it inspects the JSON-RPC body of each `/mcp` POST, and a `tools/call` for a name in `tools.ManageScopeTools` from a caller without `canManage` gets an HTTP `403` with a `WWW-Authenticate: Bearer error="insufficient_scope"` challenge, without ever reaching the MCP handler. This lets an OAuth client request `read:all` up front and step up to `manage:all` only when the user actually attempts a write, rather than needing both scopes from the first consent screen. The OAuth Protected Resource Metadata document (`scopes_supported`) accordingly advertises both `read:all` and `manage:all` by default (`tools.DefaultScopes()`), so a client can request both up front if it chooses to — the per-call 403 is still what tells a caller which scope a specific tool needs, not the PRM. A client that ignores advertised scopes entirely (see `tools.IsScopeBlindClient`) is treated as having requested `tools.DefaultScopes()` (including `manage:all`): such a client offers no consent UI to withhold a scope from, so it gets the same default behavior any other client gets by requesting both scopes up front, and users rely on per-call "ask" policies for write tools regardless of how the scope was granted.
- **Staff-only tools** (the LFX Lens-backed tools and their guidance) are gated on the `lf_staff` JWT claim in addition to `canRead`, and remain absent from `tools/list` for non-staff callers — the claim cannot be stepped up like a scope, so there is nothing to discover ahead of time.
- **Signed-in-only tools** (the LFX Insights tools) are registered only for a signed-in person in addition to `canRead` (see **Signed-in-only tools** below).

In stdio mode (no auth token), `callerToken` is `nil`, so `canRead`/`canManage`/`isStaff`/`isStaffClaim` are all `true` and every enabled tool is registered without restriction, except the signed-in-only tools, which are registered without a signed-in person's token only in the stdio exception below (there is no HTTP layer, so `requireManageScopeHTTP` never runs).

Adding a new write tool means registering it under `canRead` in `newServer()` (like a read tool) and adding its name to `tools.ManageScopeTools` in `internal/tools/scopes.go`, so the step-up middleware knows to gate it at call time.

**Staff-only tools.** The LFX Lens-backed tools and their guidance (the names in `staffOnlyTools`, `cmd/lfx-mcp-server/main_test.go`) are registered only when `canRead && isStaff`. `isStaff` is `tools.IsStaffCaller(callerToken)`: true for LF staff user tokens (`tools.IsLFStaff`), machine tokens (`tools.IsMachineAccount`) and a nil token (stdio, or HTTP with no `-mcp_api.auth_servers` configured); for every other caller these tools never appear in `tools/list`. A new tool of that kind uses the same gate and is added to `staffOnlyTools`, which `TestNewServer_LensToolsAreStaffOnly` checks.

**Staff-claim-only tools.** A tool that returns data about any LF account is staff-claim-only: it is registered only when `canRead && isStaffClaim`. `isStaffClaim` is `tools.IsStaffClaimCaller(callerToken, cfg.Mode == "stdio")`: true for a signed-in person whose token carries the `lf_staff` claim, and for a nil token in stdio mode. Unlike `isStaff` it is false for a machine account, for a static API key, and for a nil token on an HTTP server (one with no `-mcp_api.auth_servers` configured). The LF account tools (`get_lf_account`, `search_lf_accounts`) are the tools of this class today; they are the names in `staffClaimOnlyTools` (`cmd/lfx-mcp-server/lf_account_gate_test.go`), which `TestNewServer_LFAccountToolsAreStaffClaimOnly` checks for every kind of caller. A new tool of that kind uses the same gate and is added to that list; `staffOnlyTools` keeps the Lens tools only.

**Signed-in-only tools.** A tool that acts upstream as the signed-in person is registered only when `canRead && tools.IsSignedInPersonCaller(callerToken)`. `IsSignedInPersonCaller` is false for a machine account, for a static API key, and for a nil token in every mode, stdio included. The one exception is stdio with a personal access token: when `insights_token`/`LFXMCP_INSIGHTS_TOKEN` is set, a stdio server (nil token) also registers the Insights tools (`tools.IsInsightsLocalCaller`, checked only when `cfg.Mode == "stdio"`), and they call the Insights API as that developer. The setting is refused in HTTP mode, so no HTTP caller ever passes this way, and the tools are still listed only when the stdio server's `suites` setting selects `insights-tools`.

The LFX Insights tools (`query_lfx_insights`, `explore_lfx_insights`) are the signed-in-only tools today. They also need `tools.InsightsConfigured()` (an Insights API client exists). They are in `defaultTools` and in the `insights-tools` suite (see [Tool suites](#tool-suites)), so they are listed only for a request that selects it; `TestToolSuites_InsightsToolsAreNeverListedWithoutTheirSuite` and `TestToolSuites_DescriptionBytes` run with the Insights API configured, so they check the real tools. They are the names in `insightsTools` (`cmd/lfx-mcp-server/insights_gate_test.go`), which `TestNewServer_InsightsToolsAreSignedInOnly` checks for every kind of caller. `explore_lfx_insights` serves its cached spec without asking upstream who the caller is, so this gate is the only thing between it and a caller with no person behind the token.

**Routing between the warehouse and Insights.** Which source answers which question follows [ADR-0028](https://github.com/linuxfoundation/insights/blob/main/api/docs/arch/adr/0028-insights-data-in-the-lfx-mcp.md): each question has one source, chosen by what it is about, and the other is never tried when the first cannot answer. The warehouse tools (standard metrics, semantic layer, `query_lfx_lens`) answer activity on LF projects and foundations (by country or region too), memberships, Salesforce accounts, events, training, meetings, a foundation's average health and LF report figures. Insights answers collections (a foundation's curated collection, never the project with the foundation's slug), one project's health score, badges, security, packages, development metrics (pull requests, issues, review and merge times, active days), contributor retention, the OSS Index, projects outside the LF and anything asked of Insights by name, and is the only source for callers who are not staff. An answer names its source and window. It sets a warehouse figure beside an Insights figure only when the caller asks for both, each labelled with its source and window, and names a difference in concept (subprojects, collections vs foundations, CDP organizations vs Salesforce accounts, week starts, default windows) only then or when asked why the sources differ; it never works out a gap between them. The routing lives in two places. The `query_lfx_insights` description carries it for every caller who sees the Insights tools, worded to read right with or without the warehouse tools in the list. The guidance tools put `internal/tools/guidance/insights-routing.md` before their document only when the same server lists `query_lfx_insights` (`RegisterSemanticLayerGuidance(server, listsInsights)`), so a staff caller who has not selected the suite gets the guidance byte for byte as before, and `TestGuidanceNamesNoOtherSurface` still holds for the documents themselves; `TestInsightsRoutingNeverReconciles` holds the routing to the same rule (it names Insights as a source, never as a figure to explain away, and puts both sources' figures together only when the caller asks for both), and `TestNewServer_GuidanceRoutesToInsightsOnlyWhenListed` checks the wiring. The warehouse tools' descriptions do not name Insights: a suite must not change another tool's listing (`TestToolSuites_SelectedSuiteAddsOnlyItsTools`), and they already send the model to the guidance before the first call.

There are two ways to switch the Insights tools off:

1. Leave them out of `LFXMCP_TOOLS` (a deployment on the default list sets an explicit one), or unset `insights_api_url`. Either hides them from every caller once the pods restart: both are read at start-up.
2. Change the Insights Worker's `JWT_CLIENT_IDS` on the API side. The Insights team owns this switch.

### Tool suites

A tool can belong to a **suite**: it is then listed only for a request that selects the suite,
with the `suites` query parameter on the MCP endpoint (`/mcp?suites=insights-tools`) or the
`X-LFX-MCP-Suites` header (`tools.SuitesQueryParam`, `tools.SuitesHeader`). Suites let a tool be
tried by the people who install it before every caller sees it.

- **Membership lives in one map**, `tools.ToolSuites` (`internal/tools/suites.go`): tool name
  (committee-mode) to suite. A tool in no suite is not in the map. Put a tool in a suite by adding
  its line; move it into the normal list by deleting its line; retire a suite by deleting all its
  lines. `TestToolSuites_InsightsTools` pins the Insights tools to `insights-tools`.
- **Selection is per request.** `newRequestServer` reads the request's suites with
  `tools.ParseSuites` and builds the server with `newServerWithSuites`. Right after the deployment's
  `tools` setting is read, every enabled tool whose suite is not selected is dropped; the
  registration gates then run unchanged. So a tool is listed only when the deployment enables it,
  its suite is selected and its own gate passes, and a `tools/call` for it on a request that does
  not select its suite gets the SDK's unknown-tool error. `newServer` (most tests)
  selects no suite; a stdio server selects the suites in its `suites` setting (`stdioSuites`,
  read with the same rules), which `validateSuites` refuses in HTTP mode.
- **A suite only hides tools; it is not a security gate.** Anyone can add `?suites=` to the URL.
  A tool in a suite takes the same gate it would take without one (`canRead`, `isStaff`,
  `isStaffClaim`, the people-data rule).
- **Names** are lower-case letters, digits and hyphens, at most 64 bytes; at most 16 are read
  per request, from the parameter and the header together. A name that is no suite is ignored and
  noted at DEBUG (without the name, which comes from the request), never refused, so a URL that names a retired suite keeps working.
- **No selection is today's list.** `TestToolSuites_NoSelectionIsUnchanged` checks, on a test
  membership (so before any real suite tool is registered) and for every kind of caller and the
  deployments it lists, that a request selecting no suite gets byte for byte the list it would get
  with no suite membership at all, minus the suites' own tools, and that selecting every suite
  gives that whole list.
  `TestToolSuites_InsightsToolsAreNeverListedWithoutTheirSuite` fails if a tool named for Insights
  is listed without `insights-tools`.

### People data for non-staff callers

Tools that return people records (group members, meeting registrants, past
meeting participants, and the people fields of meeting, past meeting,
recording, transcript, summary and attachment records) return, to a caller without
**full view**, only what LFX Self Serve renders on screen to that same
person. The rules live in `internal/tools/people_visibility.go` (groups),
`people_visibility_meetings.go` (meetings) and
`people_visibility_mailing_lists.go` (mailing-list members); the tool
descriptions state each rule in user terms. Mailing-list members follow the
platform's intended rule rather than today's screen: a list's members are
shown only to the list's managers and auditors (`writer` or `auditor` on
`groupsio_mailing_list:<uid>`, both checked, since in the access model
auditor does not include writer), and every caller is shown their own
subscriptions on any list, matched by username or e-mail as for meeting
registrants and participants (`isOwnRecord`). This is deliberately stricter than LFX
Self Serve, which currently shows a public list's members, with e-mails, to
any signed-in user; the MCP server applies the intended rule ahead of the
platform fix. Member records, membership key contacts, org committee seats
and project settings are not under the rule yet (product decisions
pending); `nonPeopleTools` in `cmd/lfx-mcp-server/main_test.go` records
that. The LF account tools are outside the rule too: they are registered
only for staff-claim callers, who all have the full view, so the rule has
no caller to narrow them for.

- **Full view** is `tools.IsFullViewCaller(callerToken)`: `IsStaffCaller`
  (nil token, `lf_staff`, machine account) **or** `IsAPIKeyCaller` (a static
  API key; such integrations act upstream with the M2M token, whose principal
  holds no relations, so filtering them would return nothing). API keys are
  full view without being staff: the Lens tools stay absent for them.
  `newServer()` decides once per request and hands the flag to handlers
  through the context (`tools.WithFullView`, a receiving middleware like
  `tools.WithLogger`); `tools.HasFullView(ctx)` reads it and reports
  **false when the flag is absent**, so a handler reached without the
  middleware narrows rather than widens.
- **Shaping happens in the handler**: the view is decided and the query
  narrowed before the upstream call, and records are selected and projected
  after it; never at registration and never through the allowlist. A full-view caller takes
  none of these paths and makes no extra upstream call. The rules only ever
  remove records or fields; a tool never returns anything it did not return
  before.
- **Predicates run as the caller**, with the exchanged token:
  `Clients.CheckRelations` (the V2 access-check, batched, de-duplicated,
  strict), the committee settings read, and query-service lookups. Never
  with the M2M token.
- **Fail closed.** If any predicate call fails for a non-full-view caller
  the tool returns `peopleVisibilityUnavailableMessage` and **no records**;
  an empty page next to a failure would read as absence.
- **Never count or name what was withheld.** Searches keep the `page_token`,
  return short pages and use the `searchWarnings` contract; totals describe
  what is returned; a lookup whose record the rule drops returns the very
  text that lookup gives a record that is not visible at all: the
  query-backed lookups `lookupNotVisibleMessage`, a service-backed lookup
  (`get_committee_member`) the text `friendlyAPIError` gives that service's
  404 (`serviceLookupNotVisibleMessage`). Participants are de-duplicated
  only after the records the caller is not shown are dropped, only within
  one meeting, and, outside the meetings the caller organizes, with the
  caller's own records apart from the hosts', so a merge only ever joins
  records with the same view and never carries a field that view hides.
- **The scope is one object, decided before the query.** Self Serve shows
  registrants and participants per meeting, so a caller without full view
  must name a `meeting_id` (registrants) or a `past_meeting_id` or a date
  range (participants); a page over a whole project or group is refused
  rather than read and emptied. The view is decided first, and the query is
  then **narrowed to the records the caller may be shown** (`filters_or` on
  the caller's identity and, where hosts are shown, `host:true`;
  `participantNarrowing`) or skipped altogether when the view shows nothing
  — so a `page_token` never spans records the caller is not shown and paging
  cannot count them. Group member searches follow the same order: the
  views of the group named, or of every group of the project visible to the
  caller (`projectGroupUIDs`), are decided first, and the query reads every
  member of the groups whose list is shown and the chairs of the others
  (`projectRosterFilters`, `committeeChairFilters`). A group member search
  with neither scope, or over a project whose clause would exceed
  `peopleFilterChunk` terms, is refused: it could not be narrowed. The
  post-query selection stays as a second check, and decides the view of any
  group the narrowing did not cover (a member record whose project tag is
  stale). Mailing-list member searches take the same shape: the list named,
  or every list of the project visible to the caller
  (`projectMailingListUIDs`, paged and capped), is checked first. A list
  named that the caller manages or audits is read whole; any other search
  is narrowed with one `filters_or` clause (`mailingListMemberFilters`) on
  `mailing_list_uid` of the lists the caller manages or audits plus the
  caller's identity terms (`participantNarrowing`: `username`, the e-mail
  as given and lowercased), which the query service ANDs with the list or
  project tag and `name`. A list named that the caller does not manage or
  audit therefore reads only their own records on it, and a search with
  neither scope reads their own subscriptions across lists; `name` runs
  within that set, so it cannot probe for anyone else. A caller shown no
  list and carrying neither username nor e-mail gets an empty page and no
  query is sent. A project with more lists than the lookup reads, or whose
  clause would exceed `peopleFilterChunk` terms, is refused with a tool
  error naming the allowed form. `get_mailing_list_member` decides the list
  before the fetch: for a list the caller does not manage or audit it
  fetches the record as the caller and returns it only when it is their
  own; any other record gets the mailing list service's 404 text
  (`serviceLookupNotVisibleMessage`), as a missing member does. The mailing-list
  rule's own texts do not say "what LFX Self Serve shows", since the rule
  is stricter than that screen: its count refusal is
  `mailingListMemberCountRefusal` rather than `countRefusal`, and it fails
  closed with `mailingListVisibilityUnavailableMessage` rather than
  `peopleVisibilityUnavailableMessage`.
- **Refuse filters that can probe for a person** (`name`, `org_name`,
  e-mail or username tags, `filters_or` / `filters_all` on people fields)
  wherever the rule would not show the caller that list, with a tool error
  that names the allowed form. For groups, `name` also matches the username,
  which the Members tab never shows, so it is accepted only from a group's
  writers; `organization_name` from anyone shown the member list. Over a
  whole project the same holds for every group of the project visible to
  the caller (`personFilterShown`).
  `count_lfx_resources` applies the same gate per people type
  (`peopleCountGate`): `groupsio_member` is counted only with
  `parent=groupsio_mailing_list:<uid>` for a list the caller manages or
  audits (list records and their `subscriber_count` stay ungated); for
  `v1_meeting` and `v1_past_meeting` it accepts
  `filters_or` / `filters_all` only on an allowlist of the record's own
  fields (`meetingCountFilterFields`) and `date_field` only from
  `meetingCountDateFields`, so no field naming a person has to be enumerated;
  `v1_meeting_attachment` and `v1_past_meeting_attachment` follow the same
  rule with `attachmentCountFilterFields` and `attachmentCountDateFields`.
  `search_meeting_attachments` (`meeting_attachment.go`) removes the
  attachment's creator, editor and uploader without full view, and `file_url`
  (the upload's storage key) for every caller; `attachmentDroppedFields` is
  the one place that rule lives, and every other field of the record stays.

Adding a people tool: decide the view per parent object with one of the
`*Views` predicates (or add one next to them) before the query, narrow the
query to what the view shows, project each record with the matching
`project*` function after it, short-circuit on `HasFullView(ctx)`, add its
name (both terminology modes) to `tools.PeopleToolNames`, and add the tool
to the registry the people-tool tests walk (`peopleTools` in
`internal/tools/people_tools_registry_test.go`). Every tool `newServer()`
registers must be either in `PeopleToolNames` or declared with its reason in
`nonPeopleTools` (`cmd/lfx-mcp-server/main_test.go`):
`TestNewServer_EveryToolDecidesOnPeopleData` fails until it is, and
`TestPeopleTools_RegistryIsComplete` fails until every name in
`PeopleToolNames` has a registry entry. The full-view walk compares each
tool's output byte for byte with goldens in
`internal/tools/testdata/people_full_view/`, generated from the handlers at
`origin/main` before this rule existed; `fullViewCallCases`
(`people_full_view_cases_test.go`, which uses only helpers that existed
there) adds the counts, `count_only`, date-range, project-scope and
filtered calls, with their upstream requests. Regenerate a golden only from
a checkout that predates the people rules, never from the branch under
test.

### Known gaps: a rule a tool applies in place of the owning service

When the owning service does not enforce a rule and LFX Self Serve applies
it in its own code, a tool may apply the same rule. Mark every such place
with a comment that starts `// Known gap: `, so that
`grep -rn "Known gap:" internal/` lists them all. The comment states the rule
the tool applies, where LFX Self Serve applies it, and what removes it
(normally: the owning service enforces the rule). It does not describe what
a caller of the API could obtain. Remove the code and the comment together
when the service enforces the rule.

### Tool Implementation Steps

1. **Create a new file** in `internal/tools/` (e.g., `my_tool.go`)
2. **Define the input struct** with JSON schema tags
3. **Implement the handler function** with tool logic
4. **Create a registration function** calling `mcp.AddTool` directly
5. **Call the registration function** in `main.go`, gated on `canRead` (add write tools to `tools.ManageScopeTools` too — see Scope Enforcement above), for staff-only tools on `canRead && isStaff`, or for staff-claim-only tools on `canRead && isStaffClaim`, or for signed-in-only tools on `canRead && tools.IsSignedInPersonCaller(callerToken)`. A tool that is tried before every caller sees it also gets a line in `tools.ToolSuites` (see [Tool suites](#tool-suites))

### Example Tool Implementation

**File: `internal/tools/my_tool.go`** (read-only tool)

```go
// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package tools

import (
    "context"
    "fmt"

    "github.com/modelcontextprotocol/go-sdk/mcp"
)

// MyToolArgs defines the input parameters for the my_tool tool.
type MyToolArgs struct {
    Param1 string `json:"param1" jsonschema:"Description of parameter 1"`
    Param2 int    `json:"param2,omitempty" jsonschema:"Optional parameter 2"`
}

// RegisterMyTool registers the my_tool tool with the MCP server.
func RegisterMyTool(server *mcp.Server) {
    mcp.AddTool(server, &mcp.Tool{
        Name:        "my_tool",
        Description: "Brief description of what the tool does",
        Annotations: &mcp.ToolAnnotations{
            Title:        "My Tool",
            ReadOnlyHint: true,
        },
    }, handleMyTool)
}

// handleMyTool implements the my_tool tool logic.
func handleMyTool(ctx context.Context, req *mcp.CallToolRequest, args MyToolArgs) (*mcp.CallToolResult, any, error) {
    result := fmt.Sprintf("Processed: %s with value %d", args.Param1, args.Param2)
    
    return &mcp.CallToolResult{
        Content: []mcp.Content{
            &mcp.TextContent{Text: result},
        },
    }, nil, nil
}
```

For a **write tool** (where `ReadOnlyHint` is `false` / unset):

```go
func RegisterMyWriteTool(server *mcp.Server) {
    mcp.AddTool(server, &mcp.Tool{
        Name:        "create_thing",
        Description: "Create a new thing",
        Annotations: &mcp.ToolAnnotations{
            Title:           "Create Thing",
            // DestructiveHint: always set explicitly on write tools.
            // false for create operations; true for update and delete.
            DestructiveHint: boolPtr(false),
        },
    }, handleCreateThing)
}
```

**Register in `cmd/lfx-mcp-server/main.go`:**

```go
import (
    "github.com/linuxfoundation/lfx-mcp/internal/tools"
    "github.com/modelcontextprotocol/go-sdk/mcp"
)

func runStdioServer() {
    // ... server setup ...
    
    // Register tools.
    tools.RegisterUserInfo(server)
    tools.RegisterMyTool(server)  // Add your new tool
    
    // ... run server ...
}
```

### JSON Schema Tags

The MCP Go SDK uses `jsonschema` struct tags for automatic schema generation:

```go
type ToolArgs struct {
    Required   string  `json:"required" jsonschema:"This parameter is required"`
    Optional   *string `json:"optional,omitempty" jsonschema:"This parameter is optional"`
    Number     int     `json:"number" jsonschema:"A numeric parameter"`
    WithEnum   string  `json:"status" jsonschema:"enum=active,inactive,pending"`
}
```

### Content Types

MCP supports various content types in tool responses:

```go
// Text content
&mcp.TextContent{Text: "Plain text response"}

// Multiple content items
return &mcp.CallToolResult{
    Content: []mcp.Content{
        &mcp.TextContent{Text: "First part"},
        &mcp.TextContent{Text: "Second part"},
    },
}, nil, nil
```

### Query-backed search results

The query service returns only the records the caller can view. By design,
an empty page looks the same whether nothing matched or nothing matching is
visible, and the service walks past pages where the caller can see nothing,
so an empty page with a `page_token` only means more pages remain. Every
search tool backed by the query service follows one result contract so
agents do not read an empty page as proof of absence:

- **Output type**: return a package-level result type as the handler's
  concrete `Out`, never `any` or a function-local struct, so the tool
  publishes an `outputSchema`. For a plain page of resources, return
  `resourceSearchResult` built by `newResourceSearchResult`; do not add
  another type with the same fields. Its items are `searchResource` values
  (plain `Type`/`ID` strings and a `Data` object), not `querysvc.Resource`.
  Prefer plain types over pointers and `any` where a plain type works: the
  SDK's schema generator marks pointers as nullable and publishes `any` as a
  bare `true` schema (see lfx-mcp#154).
- **Warnings**: carry a top-level `warnings` key (`json:"warnings,omitempty"`)
  filled only by the shared `searchWarnings` helper, passing whether the
  request itself carried a `page_token` (a continuation).
  A more specific statement of the same event (such as the roster-coverage
  note on `search_committee_members`) replaces the generic warning; it is
  not added next to it, so it must keep the generic warning's visibility
  caveat. The one addition is `search_meetings`: when it shortens a
  meeting's occurrence list to the occurrences that fit the query, it sets
  `occurrences_omitted` in that meeting's `Data` and appends one occurrence
  note, pointing to `get_meeting` for the full list, after any access
  warning.
- **One text block**: return exactly one `TextContent`, the indented JSON of
  the same value returned as structured output. Do not prepend warning
  blocks.
- **Errors**: a handler with a typed `Out` returns a failure as
  `nil, <zero value>, toolError(msg)`, never as an `IsError` result next to a
  zero value: the SDK publishes any non-error output as structured content,
  and an empty result next to an error reads as an empty page. Error results
  carry no structured output.
- **Wording**: say only what the caller can see and what to do next. Never
  report counts of, or claim the existence of, records the caller cannot
  see.

`search_past_meeting_participants` is the one exception to the output type:
its shape depends on `count_only`, so its `Out` is `any` and it publishes no
`outputSchema`. It still returns its page as structured content, the same
value as its JSON text, with the same `warnings` key.

Lookups by UID that go through the query service (`get_meeting`,
`get_meeting_registrant`, `get_past_meeting_participant`) cannot tell a
missing record from one the caller may not view either. On an empty answer they return the shared
`lookupNotVisibleMessage`, never a bare "not found": no such record is
visible to the caller, it may not exist or may not be shared with them, and
they can check the UID or ask someone with access. A lookup that calls an
LFX v2 service other than the query service (such as `get_past_meeting`,
which reads the meeting service) reports that service's 404 through
`friendlyAPIError`, which gives it the standard access message (see
[Upstream HTTP status](#upstream-http-status)).
`get_past_meeting` reads its recording and transcript from the query service;
when either is absent it adds a note saying none is visible to the caller,
next to its existing fetch-failure warnings. It then lists the past meeting's
materials (`meeting_material.go`): its summary, its own attachments and the
series' attachments that apply to it (series-wide, or of its occurrence),
read one after another as the caller, up to 50 records per source, with a
warning when a source fails or has more. A missing summary or attachment adds
no note: an absent item is simply not listed. Attachment records are dropped
and trimmed as `search_meeting_attachments` drops and trims them.

`read_meeting_material` returns a material's text and nothing of its record.
The transcript and file text are read and paged by the meeting service's
text routes (`/itx/past_meetings/{id}/transcript`, and
`/attachments/{attachment_id}/text` under a past meeting or a meeting), which
check access and page; the tool passes `offset` and `limit` through and never
pages or extracts text itself. `lfxv2.MeetingTextClient` calls them, written
by hand like the access-check client so that they need no newer
meeting-service module than the other meeting tools, through the same
token-adding HTTP client as the generated clients. A
failure the service explains (no transcript, a file type it cannot read, a
file no longer stored, try again) is shown with the service's own message.
The summary is read whole from the query service by its lookup tag; an
attachment is first found in the query service by its uid tag, which gives
its parent and so the route to call. Nothing is read when the caller cannot
see the record.

Without full view, a meeting's materials (recording, transcript, AI summary,
attachments) follow LFX Self Serve's screen, not only the index, in two
ways. A meeting set to "Invited guests only" (`restricted`) shows them only
to a caller with full access to it, with the relations Self Serve checks
(`hasMeetingFullAccess`, and `checkPastMeetingAccess` on its server): for a
past meeting an organizer, a host, invitee or attendee, a member of one of
its committees, or a registrant of its meeting; for an upcoming meeting an
organizer or a registrant. And a meeting whose record the caller cannot read
(an index lag included) shows none, as Self Serve shows a meeting's
materials only to a caller with full access to it. A meeting the caller can
read that is not restricted, public or private, is not narrowed by this
rule. The rule lives in `meeting_material_access.go` and is a known gap
(above): `get_past_meeting` then lists no recording, transcript or
materials, with the same notes as for none visible, and lists the series'
attachments only when the meeting itself is not withheld;
`read_meeting_material` answers as for a material not visible (the
transcript with the route's 404 text); `search_past_meeting_summaries` and
`search_meeting_attachments` return an empty page for such a meeting named,
and drop its records from a project page; and `count_lfx_resources` refuses
an attachment count that names such a meeting (its parent, or a
`meeting_id` or `meeting_and_occurrence_id` term), worded as the registrant
count's refusal. A caller with full view is not narrowed; a material record
without its parent's id (which the indexer contract always publishes) is not
shown without full view; a failed check fails closed with
`peopleVisibilityUnavailableMessage`.

### Tool Annotations

All tools should include a `mcp.ToolAnnotations` struct to provide metadata hints to MCP clients (e.g., Claude). Annotations help clients decide how to present tools and whether to confirm before calling them.

```go
boolPtr := func(v bool) *bool { return &v }

Annotations: &mcp.ToolAnnotations{
    Title:        "Human Readable Title",
    ReadOnlyHint: true,                // True if the tool makes no mutations.
    // DestructiveHint: boolPtr(false), // Set when ReadOnlyHint is false and the tool is non-destructive.
    // OpenWorldHint:  boolPtr(false),  // Override only for truly closed-world tools (see below).
},
```

**`ReadOnlyHint`** (bool, default `false`) is the most impactful annotation — clients use it to decide whether to auto-confirm tool calls. Set it to `true` for any tool that only reads data and has no side effects.

**`DestructiveHint`** (`*bool`, default `true`) is only meaningful when `ReadOnlyHint` is `false`. Set it to `false` for write tools that are additive or non-destructive (e.g., creating a new resource vs. deleting one).

**`OpenWorldHint`** (`*bool`, default `true`) signals whether the tool interacts with an external, stateful system. The key distinction is not whether you own the API — it's whether the environment is fully controlled and deterministic:

- **Set to `true` (or omit, since it's the default)** for any tool that calls an external API, including LFX's own services. Even for APIs we own, results can change between calls as data mutates on the server, network failures are possible, and write operations have real-world side effects. The tool doesn't fully control what it's reading or modifying, so the world is open.

- **Set to `false` only** for tools that are genuinely closed-world: pure in-process computations, static config lookups that never change, or in-memory operations with no network calls. These are the exception, not the rule.

Focus annotation effort on `ReadOnlyHint` and `DestructiveHint` — those have the most impact on client behavior. For `OpenWorldHint`, the default of `true` is correct for virtually all LFX API tools; only override it when you are certain the tool has zero external interaction.

## Testing Patterns

### Manual Testing via stdio

Test the server by sending JSON-RPC messages. In stdio mode, `user_info` accepts `-lfx_token`/`LFXMCP_LFX_TOKEN` as its `/userinfo` bearer (the same token used for LFX API calls), so it works end to end:

```bash
# Initialize and call tool
(echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1.0.0"}}}';
 echo '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"user_info","arguments":{}}}';
 sleep 0.5) | LFXMCP_LFX_TOKEN="$(lfx auth token)" ./bin/lfx-mcp-server -mode=stdio
```

Without `-lfx_token`/`LFXMCP_LFX_TOKEN` set, the same command still runs (no crash), but the call fails with "Authentication token required". See README's "Local (stdio) mode" section for using `-lfx_token` with other LFX data tools.

### Manual Testing via HTTP

The call below is expected to fail with 401 "no bearer token" — it has no real `Authorization` header carrying an MCP-audienced OAuth token, so this only demonstrates the transport and error handling. For an actual OAuth flow against localhost, use MCP Inspector (README's "MCP Inspector" section; localhost is only a supported target in dev, so point `-mcp_api.auth_servers`/`LFXMCP_MCP_API_AUTH_SERVERS` at the dev tenant instead of the default production issuer).

```bash
# Start the server, enabling only user_info, against the dev auth tenant.
LFXMCP_TOOLS=user_info LFXMCP_MCP_API_AUTH_SERVERS=https://linuxfoundation-dev.us.auth0.com ./bin/lfx-mcp-server -mode=http &

# Call the tool.
curl -X POST http://localhost:8080/mcp \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"user_info","arguments":{}}}'
```

Responses are returned as Server-Sent Events (SSE) with `event: message` and `data:` fields — except the 401 above, which the auth middleware returns as plain text before reaching the SSE-producing handler.

### Integration Test Script

The `scripts/test_server.sh` script provides comprehensive testing:

```bash
./scripts/test_server.sh
```

This tests:
- Server initialization
- Tool discovery (`tools/list`)
- Tool execution with various parameters
- Error handling

## Build System (Makefile)

### Available Targets

| Target          | Description                       |
|-----------------|-----------------------------------|
| `all`           | Clean, check, and build (default) |
| `build`         | Compile the binary                |
| `clean`         | Remove build artifacts            |
| `fmt`           | Format Go code                    |
| `vet`           | Run go vet                        |
| `lint`          | Run golangci-lint                 |
| `check`         | Run fmt, vet, and lint            |
| `run`           | Build and run in stdio mode       |
| `test`          | Run Go tests                      |
| `test-coverage` | Run tests with coverage           |
| `deps`          | Download and tidy dependencies    |
| `install-tools` | Install development tools         |

### Build Flags

The Makefile uses optimized build flags:
- `-ldflags="-s -w"` for smaller binaries
- Output to `./bin/lfx-mcp-server`

## Environment Variables

The server supports configuration via environment variables with the `LFXMCP_` prefix. **Environment variables override command-line flags.**

| Flag                            | Env Var                               | Default        | Description                                                       |
|---------------------------------|---------------------------------------|----------------|-------------------------------------------------------------------|
| `-mode`                         | `LFXMCP_MODE`                         | `stdio`        | Transport mode: `stdio` or `http`                                 |
| `-http.host`                    | `LFXMCP_HTTP_HOST`                    | `127.0.0.1`    | HTTP server bind address                                          |
| `-http.port`                    | `LFXMCP_HTTP_PORT`                    | `8080`         | HTTP server port                                                  |
| `-debug`                        | `LFXMCP_DEBUG`                        | `false`        | Enable debug logging with source locations                        |
| `-debug_traffic`                | `LFXMCP_DEBUG_TRAFFIC`                | `false`        | Log outbound LFX API request/response bodies                      |
| `-tools`                        | `LFXMCP_TOOLS`                        | `defaultTools` | Comma-separated list of tools to enable                           |
| `-committees_as_groups`         | `LFXMCP_COMMITTEES_AS_GROUPS`         | `false`        | Rebrand committee tools to use "group" terminology (feature flag) |
| `-mcp_api.auth_servers`         | `LFXMCP_MCP_API_AUTH_SERVERS`         | `https://sso.linuxfoundation.org/` | OAuth authorization server URLs (comma-separated); also used as the `user_info` tool's `/userinfo` issuer |
| `-mcp_api.public_url`           | `LFXMCP_MCP_API_PUBLIC_URL`           | —              | Public URL for MCP API (OAuth PRM)                                |
| `-mcp_api.scopes`               | `LFXMCP_MCP_API_SCOPES`               | —              | OAuth scopes (comma-separated)                                    |
| `-client_id`                    | `LFXMCP_CLIENT_ID`                    | —              | OAuth client ID for token exchange                                |
| `-client_secret`                | `LFXMCP_CLIENT_SECRET`                | —              | OAuth client secret                                               |
| `-client_assertion_signing_key` | `LFXMCP_CLIENT_ASSERTION_SIGNING_KEY` | —              | PEM-encoded RSA private key for client assertion (RFC 7523)       |
| `-token_endpoint`               | `LFXMCP_TOKEN_ENDPOINT`               | —              | OAuth2 token endpoint URL (RFC 8693)                              |
| `-lfx_api_url`                  | `LFXMCP_LFX_API_URL`                  | —              | LFX API base URL and OAuth2 audience                               |
| `-lfx_token`                    | `LFXMCP_LFX_TOKEN`                    | —              | Static LFX bearer token, used directly instead of SSO/CTE/M2M (stdio mode only; see README's "Local (stdio) mode") |
| `-onboarding_api_url`           | `LFXMCP_ONBOARDING_API_URL`           | —              | Base URL of the member onboarding service                         |
| `-onboarding_api_audience`      | `LFXMCP_ONBOARDING_API_AUDIENCE`      | —              | Auth0 resource server audience for the member onboarding API      |
| `-lens_api_url`                 | `LFXMCP_LENS_API_URL`                 | —              | Base URL of the LFX Lens service                                  |
| `-lens_api_audience`            | `LFXMCP_LENS_API_AUDIENCE`            | —              | Auth0 resource server audience for the LFX Lens API               |
| `-insights_api_url`             | `LFXMCP_INSIGHTS_API_URL`             | —              | Base URL of the LFX Insights API, without the version path (the MCP calls `/v1-alpha`) |
| `-insights_api_audience`        | `LFXMCP_INSIGHTS_API_AUDIENCE`        | —              | Auth0 audience for the LFX Insights API; signed-in users' MCP tokens are exchanged for it (HTTP mode only, never for M2M or API-key callers) |
| `-suites`                       | `LFXMCP_SUITES`                       | —              | Tool suites a stdio server lists (comma-separated, `tools.ParseSuites` rules); refused in HTTP mode, where each request selects its own |
| `-insights_token`               | `LFXMCP_INSIGHTS_TOKEN`               | —              | Insights personal access token (`lfi_...`), sent as-is to the Insights API instead of the token exchange (stdio mode only, for local development; see README's "Local (stdio) mode") |
| `-nats_url`                     | `LFXMCP_NATS_URL`                     | —              | Platform message bus (NATS) URL, for the LF account tools         |

## MCP Client OAuth Registration (CIMD, not DCR)

LFID (our Auth0-based identity provider) does **not** support Dynamic Client Registration (DCR). It **does** support **CIMD** (Client ID Metadata Documents, the modern best-practice OAuth extension where the `client_id` is itself a URL pointing to a metadata document instead of a pre-issued opaque string).

- [`linuxfoundation/auth0-terraform`](https://github.com/linuxfoundation/auth0-terraform) registers each CIMD-based MCP client as an `auth0_client_cimd` resource in `clients_cimd.tf`, keyed by that client's metadata document URL (e.g., `https://claude.ai/oauth/mcp-oauth-client-metadata`).
- In the LFX MCP Server README, clients that don't specify a `client_id`/`clientId` at all (e.g., Goose, Claude) are relying on CIMD — the client's own metadata document is already registered in auth0-terraform.
- Clients that require a **static** `client_id` (e.g., OpenCode, Cursor) do so because their OAuth implementation doesn't support CIMD, so a conventional Auth0 client had to be created for them instead.
- When onboarding a new MCP client that supports CIMD, the deliverable is simply: find the exact CIMD metadata document URL the client uses (check the client's own OAuth/MCP docs), then add an `auth0_client_cimd` resource for it in `clients_cimd.tf` via a PR to auth0-terraform. No new lfx-mcp code changes are needed for CIMD-only clients — just add a new client section to this repo's README (no `client_id`/`clientId` needed, following the pattern of existing CIMD-based client sections).

## Error Handling Patterns

### Tool Error Responses

The SDK turns a plain Go error returned by a handler (for example
`toolError(msg)` or `fmt.Errorf(...)`) into an `IsError` tool result whose
text is `err.Error()` and which carries no structured content. Only a
`*jsonrpc.Error` becomes a JSON-RPC protocol error. When the handler returns
a nil error, the SDK publishes any non-nil output as structured content, even
next to an `IsError` result.

```go
// Handler with a typed Out (such as the query-backed search tools): return
// the failure as an error, so no zero-value output is published next to it.
return nil, resourceSearchResult{}, toolError(friendlyAPIError("failed to search meetings", err))

// Handler whose Out is `any` and which returns nil output: an IsError
// result is equivalent (errorResult builds one).
return &mcp.CallToolResult{
    Content: []mcp.Content{
        &mcp.TextContent{Text: "Error: " + err.Error()},
    },
    IsError: true,
}, nil, nil
```

See the **Errors** rule under
[Query-backed search results](#query-backed-search-results).

### Upstream HTTP status

Report an error from an LFX v2 service client (`internal/lfxv2`) with
`friendlyAPIError(op, err)`, and describe one in a partial-result warning with
`apiErrorDetail(err)`, never with `err.Error()`. Both read the HTTP status
with `lfxv2.UpstreamStatus`:

- **401**: `Unauthorized (HTTP 401)` and nothing else. A 401 means the service
  did not accept the credentials this server sent: the token exchanged for an
  HTTP caller (whose login is verified before any tool runs), the server's
  machine token, or in stdio mode the `-lfx_token` token. Asking for access
  does not fix any of these. The handler logs it at ERROR level with the
  request's context, as it logs every upstream error; the helpers add no log
  line of their own. `newToolLogger` writes a Goa typed error whose `Error()`
  is blank as its name and message, so that record keeps the upstream text.
- **403**: the shared `accessDeniedMessage`, unless the endpoint declares 403
  and the response carries the service's own message. That case is shown as
  `upstreamErrorText` renders the client's typed error: `Forbidden: <message>`
  for the meeting service, the only service whose endpoints the tools call
  that declares 403. A typed error with its own `Error()` text (the committee
  client's `ForbiddenError` returns `Forbidden`) would show only that text.
- **404**: the shared `accessDeniedMessage`, from any service: a 404 cannot
  tell a missing resource from one the caller may not see. A declared 404
  whose body the client cannot decode or validate keeps Goa's decoding or
  validation error text.
- Anything else: the upstream error text (`upstreamErrorText`).

The service API tools behind `internal/serviceapi` (Discord, email, member
onboarding, LFX Lens and the semantic layer) do not use this mapping: there
the MCP server is the authorization gate, and a 404 means not found.

### The platform message bus

`internal/authsvc` is the server's one client on the LFX platform message bus
(NATS). It asks the LFX auth service for LF accounts, for the two LF account
tools (`internal/tools/lf_account.go`), and the v1 sync helper for the
meeting-invite address that `get_lf_account` shows.

- **What the bus is for.** The bus serves these staff-claim-only brokered
  lookups and nothing else. No tool that acts with the caller's token and no
  read of a platform resource goes through it: those go through the LFX APIs,
  which authorize the caller. A fourth subject is a change to the server's
  client families and is agreed with the repository's maintainers before it
  is built. When the bus gains per-subject permissions, this client takes a
  user limited to its three request subjects and its own reply inbox.
- **Requests only, three subjects.** The package sends requests on the auth
  service's `lfx.auth-service.user_account.read` and
  `lfx.auth-service.user_account.search`, and on the v1 sync helper's
  `lfx.lookup_v1_user_meeting_email.by_username`. It exports only `Connect`,
  `Close` and the typed lookups (`AccountByUsername`, `SearchAccounts`,
  `MeetingInviteEmail`) with the errors they return; the connection, the
  generic request and the subject names are unexported. Tests hold this:
  `TestOnlyThisPackageImportsTheBusLibrary` fails if any other package
  imports the NATS library, `TestThisPackageOnlySendsRequests` if the package
  subscribes, publishes or opens a stream or a key-value store, and
  `TestRequestSubjectsAreExactlyTheThree` if its source names a fourth
  subject or sends on anything but one of the three subject constants. The
  package imports the NATS client and the standard library only.
- **The subjects and wire types are a copy.** `internal/authsvc/wire.go`
  restates the subject names, the reply strings and the wire types of
  `linuxfoundation/lfx-v2-auth-service` (`pkg/constants/subjects.go`,
  `pkg/api/user_account.go`), each with the release it was copied from,
  because that module declares a newer Go version than this one. The
  account's `organization`, `job_title` and `country` are restated at the
  auth service's release `v0.6.0`. `sign_in_blocked` is not in a release
  yet: it is restated from the pull request that adds it, which the type's
  comment names until a release does.
  `TestWireCopy_MatchesTheOwner` holds the copy to the replies the auth
  service pins. lfx-mcp imports `pkg/api` and `pkg/constants` from the auth
  service's module, and drops the copy, once lfx-mcp's Go version reaches
  that module's. The v1 sync helper's subject is restated in
  `internal/authsvc/synchelper.go`: its owner,
  `linuxfoundation/lfx-v1-sync-helper`, declares it unexported in a `main`
  package (`cmd/lfx-v1-sync-helper/main.go`), so it cannot be imported.
- **The gate is the authorization.** The auth service's account subjects and
  the v1 sync helper's lookup are for trusted internal services: they verify
  no caller token, so this server authorizes the person. No token is sent.
  The registration gate
  (`tools.IsStaffClaimCaller`) is that authorization, and on an HTTP server
  with no auth servers the bus is not connected at all
  (`accountLookupWired`).
- **Never a start-up dependency.** `authsvc.Connect` returns at once: the
  connection is made in the background and retried for as long as the
  process runs.
  Without `LFXMCP_NATS_URL` the server starts and both tools answer "not
  configured"; with the bus or the auth service down every other tool works
  and each lookup fails at once. No log line holds the bus address.
- **Each request** carries a `traceparent` header and a 12 s time-out (the
  auth service replies within 10 s of starting a request). The header is the
  trace context of the call, or that of a new unsampled trace when the call
  is not traced (`otel.Traceparent`); it is the only header, so baggage and
  every other part of the caller's request stay behind. The v1 sync helper
  has one 10 s deadline for its lookup. A whole tool call has a 30 s budget,
  which covers its requests: one, or two for an account that
  `get_lf_account` finds.
- **The two tools are two steps: find, then retrieve.** `search_lf_accounts`
  is the find step: LF usernames from a name, the start of a username, or an
  e-mail address or its start. It is one request to the account search, with
  the query as given: the auth service decides what matches, and the server
  routes nothing and restates none of its matching rules. That search is
  broad on purpose, so a match found by e-mail is a lead, not proof that the
  address belongs to the account: the description says so and points to the
  verified marks that `get_lf_account` shows. `get_lf_account` is the
  retrieve step: the account of one username (one request, the account
  read, and for an account that is found one more, the meeting-invite
  lookup). The descriptions name the step and the other tool, and the messages
  follow: a match points to `get_lf_account` (`next_step`), and "no account"
  on a get points back to `search_lf_accounts`.
- **The username rule is the auth service's.** `get_lf_account` refuses,
  before any request, only what the account read refuses: after trimming, an
  empty username, one over 128 characters, invalid UTF-8 or a control
  character. Usernames issued long ago hold spaces and other marks, so any
  other character is sent.
- **Reading a reply.** The error envelope is read before the body. A lookup
  ends as found, no account or failed. "No account" is only the exact reply
  `user not found` to the account read. Any other failure reply, a reply
  with no `success` key, a malformed reply (a found account without its
  `emails` or `logins` list, or a search success without `users`, is one:
  the service always sends the lists), a bus error or a time-out is a
  failure (`*authsvc.LookupError`): the tool answers with a tool error, never
  with "no account" or an empty list.
- **The meeting-invite address is an interim.** A found account carries a
  `meeting_invite_email` block: the e-mail address the person chose for
  meeting invitations, which is stored in LFX v1. `get_lf_account` asks the
  v1 sync helper for it with one request, whose payload is the LF username
  as plain text, not JSON: the username of the auth service's reply, never
  the caller's argument. The reply is plain text too, not the auth service's
  envelope: an address (`set`), the empty reply (`not_set`), exactly
  `error: user_not_found` (`no_v1_user`, `authsvc.ErrNoV1User`), or a
  failure. A failure is any other reply that starts with `error: `, whose
  text is never kept, a reply that cannot be an address (invalid UTF-8, over
  320 bytes, a control character or a line break), a bus error or a
  time-out. The account is returned whatever the lookup does: a failure is
  the status `unavailable` with one ERROR record, never a tool error and
  never "no account". So is an account with no username, which the auth
  service should never send: no request is made, and its ERROR record holds
  the reason `empty_username` and nothing else.
  Nothing is looked up for an account that was not found. The preference
  moves to a v2 store (linuxfoundation/lfx-self-serve-ops#2128); the subject,
  `MeetingInviteEmail`, the block and its texts are removed then.
- **Volume.** lfx-mcp has no limiter of its own: it runs as stateless pods.
  The auth service handles one request per subject at a time and bounds the
  rate of the two account subjects, per process; no caller is asked to limit
  volume. A tool call makes one request, or two for an account that
  `get_lf_account` finds, and no request is ever retried.
- **Copied, not modelled.** A found account is copied field by field from
  the auth service's reply into a fixed result type
  (`TestLFAccountResultTypes_AreFixed`). The server holds no connection or
  provider name of the identity provider; a field the service adds is not
  passed on until it is added to the result type. Fields are only ever
  added. The `meeting_invite_email` block is the one part of the result that
  is not the auth service's.
- **The use record.** Every call of either tool writes one INFO record,
  `LF account tool used`: the tool and the outcome, for a search also the
  number of matches, the limit and `limit_reached`, for a found account
  whether the meeting-invite lookup failed (`meeting_email_failed`, and
  nothing else of it), and the caller, as the middleware binds it to the logger
  of every tool call (`username`, from the token; in stdio mode there is
  none). The record has no key of its own for the caller.
  `TestLFAccountTools_UseRecordCarriesTheCaller` holds this on the real
  request path.
  No log line and no span holds a username, an e-mail, a query, a result or
  text of the auth service or of the v1 sync helper; a failed lookup is
  logged with its subject and reason only. `TestLFAccountTools_UseRecord`
  and `TestGetLFAccount_MeetingInviteEmail` hold this at debug level for
  the tools, `TestLookups_KeepIdentifiersOutOfErrorsAndLogs` and
  `TestMeetingInviteEmail_Replies` for `internal/authsvc`, which logs
  nothing, and `TestLFAccountTools_RequestPathLogsAndTracesNothingLookedUp`
  for the whole request path, the middleware and the SDK's logger included;
  `TestGetLFAccount_RequestPathLogsAndTracesNoMeetingInviteEmail` holds it
  on that path for an account that is found, against a fake of the bus.

### MCP Protocol Errors

The SDK handles most protocol-level errors automatically. Tool implementation should focus on business logic errors.

## Dependencies

### Core Dependencies

- `github.com/modelcontextprotocol/go-sdk` - Official MCP Go SDK
- `github.com/google/jsonschema-go` - JSON schema generation (indirect)
- `github.com/nats-io/nats.go` - NATS client, used by `internal/authsvc` only

### Development Tools

- `golangci-lint` - Code linting (optional)
- `jq` - JSON processing for tests

## Contributing Guidelines

1. **Add Tools**: Create new tools in `internal/tools/` following the established pattern
2. **Tool Organization**: One tool per file (e.g., `project.go`, `my_tool.go`)
3. **Registration Pattern**: Each tool should have a `Register<ToolName>(server)` function that calls `mcp.AddTool` directly — never use wrapper functions for scope enforcement
4. **Schema Tags**: Always include descriptive `jsonschema` tags
5. **Testing**: Test new tools with the test script (`./scripts/test_server.sh`)
6. **Documentation**: Update README.md for user-facing changes
7. **Code Quality**: Run `make check` before commits
8. **Package Comments**: Every new `*.go` file must include a `// Package <name> ...` doc comment immediately above the `package` declaration (required by Megalinter's revive `package-comments` rule)
9. **Go toolchain version**: Follow the `lfx-megalinter` skill's Go version
   policy. It sets `go.mod` to the latest patch of the previous stable Go
   minor and caps it at the minor bundled by the pinned MegaLinter release.

## Release Process

Releases follow [semantic versioning](https://semver.org/) (`vMAJOR.MINOR.PATCH`). The current series is v0.x; do not increment the major version unless explicitly instructed.

### Version bump guidelines

| Change type                                                                       | Version component          |
|-----------------------------------------------------------------------------------|----------------------------|
| Bug fixes, tool description/schema wording tweaks, operational changes (Helm, CI) | **patch**                  |
| New tools or substantial updates to existing tools                                | **minor**                  |
| Breaking changes or explicit instruction                                          | **major** (only when told) |

### Cutting a release

Do **not** create or push git tags manually. Instead, use the GitHub Releases UI (or `gh` CLI) to create a release; GitHub will create the tag automatically.

Steps via `gh`:

```bash
# Determine the next version by inspecting the latest tag.
LATEST=$(git tag --sort=-v:refname | head -1)  # e.g. v0.7.6
echo "Latest tag: $LATEST"
# Bump appropriately from the latest tag (patch example):
NEXT=v0.7.7

gh release create "$NEXT" \
  --generate-notes \
  --latest
```

- `--generate-notes` automatically generates release notes from merged PRs since the previous tag.
- `--latest` marks the release as the latest on the GitHub Releases page.

No additional manual steps (e.g. building binaries, updating a changelog file) are required before creating the release.
After creating the release, verify that the GitHub Actions **Publish Tagged Release** workflow triggered by the new tag completes successfully; otherwise release artifacts such as published images/charts may be missing even though the GitHub Release exists.
