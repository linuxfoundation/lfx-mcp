# LFX MCP Server — Architecture

The LFX MCP Server is a [Model Context Protocol](https://modelcontextprotocol.io/) server that
exposes LFX platform capabilities as MCP tools. It supports two transport modes:

- **stdio** — for local development; the binary reads/writes JSON-RPC 2.0 messages on
  stdin/stdout with no authentication required.
- **HTTP (Streamable HTTP)** — for production Kubernetes deployments; the `/mcp` endpoint
  accepts JSON-RPC 2.0 over HTTP with OAuth2 bearer token authentication.

```mermaid
flowchart LR
    subgraph Clients
        end_users["Interactive MCP client user"]
        m2m_client["Machine user"]
    end

    subgraph mcp["LFX MCP Server"]
        tools["Tool definitions"]
        mcp_gating[Read/write/staff<br />tool gating]
        tools -.->mcp_gating
    end

    subgraph Upstream
        lfx_api_gw["LFX Self Service APIs<br />(pass-thru auth:<br />fine-grained authorization handled by LFX)"]
        services["Other APIs<br />e.g. LFX Lens (HTTP),<br />LFX auth service (message bus)<br />(MCP-brokered authorization)"]
    end

    oauth2_cte["OAuth2 Token Exchange<br />(end-user only)"]

    end_users --->|authenticated with SSO| mcp_gating
    m2m_client --->|authenticated with client credentials| mcp_gating
    mcp_gating <-.-> oauth2_cte
    mcp_gating --> lfx_api_gw
    mcp_gating --> services
```

---

## 1. Client Authentication & Authorization

All inbound calls in HTTP mode pass through a bearer-token middleware before reaching the MCP
protocol layer. The middleware extracts scopes and custom claims from the token, which drive
tool registration: only the tools the caller is permitted to invoke are registered for that
request, so `tools/list` always reflects exactly what the caller can use.

### Stateless HTTP and per-request tool gating

The HTTP server is fully stateless — each request is handled independently, with no session
affinity required. Any pod can handle any request, so round-robin load balancing works without
Kubernetes session affinity.

Tool registration is gated on two access levels derived from the caller's token:

| Level  | Condition                                  | Grants access to          |
|--------|--------------------------------------------|---------------------------|
| Read   | token holds `read:all` **or** `manage:all` | All read-only tools       |
| Manage | token holds `manage:all`                   | Read + write/delete tools |

An additional requirement gates the staff-only tools (`query_lfx_lens`, `explore_lfx_semantic_layer`,
`query_lfx_semantic_layer`, `query_lfx_standard_metrics`, `search_social_listening_mentions`,
`get_social_listening_analytics`, `read_lfx_semantic_layer_guidance` and
`read_lfx_standard_metrics_guidance`) on top of the read scope requirement:
the caller must be staff-equivalent, either via the `lf_staff` claim (from the
`http://lfx.dev/claims/lf_staff` custom claim) or via the machine-account marker set for M2M
callers (see "MCP-brokered service APIs" below).

The LF account tools (`get_lf_account` and `search_lf_accounts`) are staff-claim-only: on top
of the read scope requirement the caller must be a signed-in person whose token carries the
`lf_staff` claim. A machine account and a static API key do not get them, and neither does a
request with no token on an HTTP server; in stdio mode, which has no token and runs for the
person who started it, they are registered.

A tool in a **tool suite** (`tools.ToolSuites`) is registered only for a request that selects
its suite, with the `suites` query parameter on the endpoint URL or the `X-LFX-MCP-Suites`
header, and then only if the checks above pass for it. A suite only hides tools until they are
tried; it grants nothing. Because the server is built per request, the selection holds for
every request of a connection, `tools/call` included. A request that selects no suite gets the
same list it would get without suites. The list still varies only with what the request itself
carries (its URL, headers and token), never with earlier requests, as the MCP specification
requires of `tools/list`.

### End-user OAuth2 JWT

The primary authentication path. The user completes an Auth0 authorization code flow in their
MCP client (Claude, Cursor, Inspector, etc.) and receives an MCP JWT. The server verifies the
token signature via JWKS (cached), checks the audience, and extracts scopes and custom claims.

MCP clients that implement [OAuth 2.0 Protected Resource Metadata (RFC 9728)](https://www.rfc-editor.org/rfc/rfc9728)
first fetch `/.well-known/oauth-protected-resource` from the MCP server to discover the Auth0
authorization server URL before starting the OAuth flow.

### Sign-in entitlement

An end-user sign-in through LFX succeeds only when the LFX account has been enabled for MCP access
and the sign-in comes from a supported client. This is enforced at sign-in, before any request
reaches this server. The server keeps no list of enabled accounts and does not re-check the
entitlement per request; an end-user token is issued only after that check. After that, this
server's scope and staff-only checks (see "Stateless HTTP and per-request tool gating" above) and
the user's own LFX permissions upstream decide what the caller can see and do. How a community member requests access is described in
[docs/community-access.md](docs/community-access.md).

### M2M client credentials

A machine caller obtains a bearer token from Auth0 via the client credentials grant and presents
it as a standard bearer token. The server follows the same JWT verification path as for end-user
tokens; the scopes embedded in the M2M JWT determine which tools are registered.

### Static API key (stop-gap)

For MCP clients that cannot complete an OAuth2 flow, static API keys can be configured via
`LFXMCP_API_CREDENTIALS_<KEY>=<secret>` environment variables. A matching key is granted
`read:all` and `manage:all` scopes — the same as a fully-privileged M2M token — so it
participates in the same scope-based tool-gating logic. These scopes are hardcoded and not
configurable per key.

> **This mechanism is a temporary stop-gap and will be retired once all consumers support OAuth2.**

---

## 2. Upstream Authentication & Authorization

Once a tool handler is invoked, the server authenticates to one or more upstream LFX APIs. There
are two distinct patterns depending on whether the upstream API supports per-user authorization
natively. The LFX Insights API adds a third, user-only pattern, described under "User-only token
exchange — LFX Insights API" below.

### Custom Token Exchange (CTE) — end-user callers

For end-user callers, the server exchanges the user's MCP JWT for an LFX Self Service token that
carries the user's identity. This is a **Custom Token Exchange** per
[RFC 8693](https://www.rfc-editor.org/rfc/rfc8693): the MCP server's own M2M client
(`LFX MCP Server`) authenticates to Auth0 using a signed JWT client assertion (RS256, RFC 7523)
or client secret, and presents the user's MCP JWT as the `subject_token`. Auth0 issues an
LFX Self Service token that carries the user's identity. The exchanged token is cached by
inbound bearer token and refreshed automatically on expiry.

### MCP-server M2M token — M2M and API-key callers

When the inbound bearer is itself an M2M JWT (Auth0 subjects for M2M tokens end in `@clients`)
or a static API key, there is no user identity to exchange. In this case the server obtains an
LFX Self Service token via a standard client credentials grant using the same M2M client — no
CTE is performed. The upstream identity is always the MCP server itself; no user identity is
present in the chain. This token is also cached and shared across all M2M and API-key requests.

### User-only token exchange — LFX Insights API

The LFX Insights API authorizes each person itself: it applies the caller's membership tier and a
rate limit per LFID ([ADR-0027](https://github.com/linuxfoundation/insights/blob/main/api/docs/arch/adr/0027-mcp-calls-insights-api-with-token-exchange.md)).
The server therefore exchanges the user's MCP JWT for an Insights-audience token
(`insights_api_audience`), through the same Custom Token Exchange profile as above but with a
second token-exchange client of its own, and sends that token to the Insights API through its
Cloudflare Worker. That second client signs in to Auth0 as the same `LFX MCP Server` client
(`client_id`, its secret or signing key, `token_endpoint`) and asks only for the other audience. When
`insights_api_audience` is set without `token_endpoint` or `client_id`, the server still starts,
but it logs a warning and does not list the Insights tools. The Worker and the API verify the token and read the user's
LFID from it, so the server runs no access-check of its own, as with the native LFX Self Service
tools.

Unlike the LFX Self Service path, there is **no client credentials fallback**. Stdio, static
API-key and M2M callers have no person to exchange for, and the server's own M2M identity would put
every such caller on one shared tier and rate limit. `lfxv2.UserTokenSource` refuses them with
`lfxv2.ErrNoUserToken` before any call to Auth0. In HTTP mode the token source is built only when both
`insights_api_url` and `insights_api_audience` are set. The one exception is local development:
a stdio server with `insights_token` set sends that developer's own personal access token to the
Insights API as-is, with no exchange, and lists the tools only when its `suites` setting selects
`insights-tools`. The setting is refused in HTTP mode, so no shared server can use one token for
every caller.

Exchanged tokens are cached in memory per MCP token and dropped 5 minutes before they expire.
Concurrent calls for the same MCP token share one exchange, and a caller that cancels does not fail
the others waiting on it. Like the other caches, each pod warms its own.

Dev and staging have no Insights audience, so the real exchange first runs in production.

### Native LFX Self Service pass-through

LFX Self Service tools (`search_projects`, `get_committee`, member, meeting, mailing list tools,
etc.) pass the LFX token (CTE token for end-user callers; MCP-server M2M token for M2M callers)
directly to LFX API calls. Authorization is handled natively by LFX and its OpenFGA backend. The
people tools additionally call the V2 access-check (and the committee settings and query-service
endpoints) with the same caller token to decide, per record, what LFX Self Serve would show that
caller on screen (for mailing-list members, the platform's intended rule instead: only the list's
managers and auditors, plus each caller's own subscriptions, which is stricter than today's
screen), and narrow their results to it (see
"People data for non-staff callers" in `AGENTS.md`); that shaping never widens what LFX returned. A tool reports an
upstream error through `friendlyAPIError` (`internal/tools/helpers.go`), which reads the HTTP
status with `lfxv2.UpstreamStatus` and returns a tool error, never a JSON-RPC error:

- **401**: only `Unauthorized (HTTP 401)`, with or without a service-authored message. A 401
  means the service did not accept the credentials this server sent: the token exchanged for an
  HTTP caller (whose own login is verified before any tool runs), the server's M2M token, or in
  stdio mode the `-lfx_token` token. Asking for access does not fix any of these. The tool handler logs it at ERROR level with the request's
  context, as it logs every upstream error; a Goa typed error whose `Error()` is blank is
  written there as its name and message.
- **403**: the standard access message when it carries no service-authored message (for example,
  a bare status with no body) or when the endpoint's Goa design does not declare it. A 403 on an
  endpoint that declares it, carrying the service's own message, is shown as the client's typed
  error renders: `Forbidden: <message>` for the meeting service, the only service whose endpoints
  the tools call that declares 403 (a typed error with its own `Error()` text would show only
  that text). On a declared
  status, a body without the fields the service's error body requires (both `code` and `message`
  for the meeting service) counts as carrying no message.
- **404**: the standard access message, from any service, since a 404 cannot tell a resource
  that does not exist from one the caller may not see. A declared 404 whose body the client
  cannot decode or validate keeps Goa's decoding or validation error text.
- Any other status, decode error or network error is shown as the upstream error text.

Partial-result warnings, such as the settings warnings of `get_project` and `get_committee` and
the recording and transcript warnings of `get_past_meeting`, describe the upstream error the same
way after their own prefix.

### MCP-brokered service APIs

The brokered services (LFX Lens, Member Onboarding and the LF account lookup of the LFX auth
service and the v1 sync helper) have no per-user authorization layer of their own. The MCP server acts as the
authorization gateway, with a different access control mechanism per service. LFX Lens and
Member Onboarding are HTTP APIs that accept only a per-service M2M token; the account lookup
goes over the platform message bus and sends no token:

**LFX Lens** — access requires read scope (`read:all` or `manage:all`) plus staff-equivalent
status in the caller's MCP JWT. The Lens-backed tools and their guidance are not registered for callers missing either
requirement, so no runtime access-check is performed. Staff-equivalent status is satisfied by
either the `lf_staff` claim (end-user callers whose LDAP groups include `lf-staff` or
`lf-contractor`) or the machine-account marker (M2M callers, identified by an Auth0 subject
ending in `@clients` — see "MCP-server M2M token" above). Because Auth0 only injects the
`lf_staff` claim into tokens issued via the authorization code flow (end-user logins), M2M
callers never receive it; instead the server infers staff-equivalence for them directly, since
access to the MCP API's M2M grant is already restricted to a small set of trusted server-side
clients. Static API-key callers are **not** treated as staff-equivalent — the API-key path sets
no machine-account marker, so Lens tools remain unavailable to them.

**Member Onboarding** — access is gated by an OpenFGA check against the LFX Self Service
access-check endpoint:

1. Obtain the appropriate LFX token: CTE token (end-user) or MCP-server M2M token (M2M /
   API-key caller).
2. Resolve the project slug → UUID via the LFX Query Service, authorized with the LFX token from
   step 1.
3. Call the LFX access-check endpoint (`POST /access-check?v=1`, backed by OpenFGA), authorized
   with the same LFX token from step 1 — **not** the service-API M2M token. The check relation is
   `project:{uuid}#writer`.
4. Acquire a separate per-service M2M token via a standard client credentials grant (same M2M
   client, different `audience`). Each service token is cached and refreshed automatically.
5. Call the service API with the per-service M2M token. The service only ever sees that M2M
   token — no user identity is forwarded.

**LF account lookup** (LFX auth service and v1 sync helper, platform message bus) — access
requires read scope (`read:all` or `manage:all`) plus the `lf_staff` claim in the caller's MCP JWT. The two account
tools are not registered for a caller missing either, so no runtime access-check is performed.
Unlike LFX Lens, the machine-account marker does not satisfy this gate: machine and static
API-key callers never reach the lookup.

The server sends requests over the platform message bus (NATS request/reply), on three
request subjects. Two are the LFX auth service's: `lfx.auth-service.user_account.read` and
`lfx.auth-service.user_account.search`. The third is the v1 sync helper's,
`lfx.lookup_v1_user_meeting_email.by_username`, which `get_lf_account` uses for the address a
person chose for meeting invitations. All three are for trusted internal services: none
verifies a caller token, and the calling service authorizes the person. No token and no caller
identity is sent, so the registration gate is the whole authorization. The auth service reads
the account from the identity provider with its own credentials; the v1 sync helper answers
with the address stored in LFX v1.

The third subject is an interim, until the meeting-invite preference has a v2 store
(linuxfoundation/lfx-self-serve-ops#2128). What is removed then: the subject,
`MeetingInviteEmail` in `internal/authsvc`, and the `meeting_invite_email` block of
`get_lf_account` with its texts.

The bus serves these staff-claim-only brokered lookups and nothing else. No tool that acts with
the caller's token and no read of a platform resource goes through it. The server only sends
requests: it does not subscribe, publish or use a stream or a key-value store, and the client
(`internal/authsvc`) is the only package that can reach the bus. A fourth subject is a change
to the server's client families and is agreed with the repository's maintainers before it is
built. When the bus gains per-subject permissions, this client takes a user limited to its
three request subjects and its own reply inbox.

The bus is never a start-up dependency: without its address (`LFXMCP_NATS_URL`) the two tools
answer "not configured", and with the bus or the auth service down every other tool works. The
auth service handles one request per subject at a time and bounds the rate of the two account
subjects, per process; no caller is asked to limit volume. The two tools are two steps, and no
request is ever retried: `search_lf_accounts` (find) makes one account search, by a name, the
start of a username or an e-mail address; `get_lf_account` (retrieve) makes one account read
and, for an account that is found, one meeting-invite lookup. The account is returned whatever
that lookup does: its failure is a status in the result, never a tool error. See "The platform
message bus" in `AGENTS.md`.

---

## 3. End-to-End Flows

### Flow 1: End-user → LFX Self Service native pass-through

Representative tool: `get_committee`

```mermaid
sequenceDiagram
    actor User
    participant Client as MCP Client
    participant MCP as MCP Server
    participant Auth0
    participant LFX as LFX Self Service API

    User->>Client: open MCP tool

    Client->>MCP: GET /.well-known/oauth-protected-resource
    MCP-->>Client: auth server URL (Auth0)

    Client->>Auth0: authorization code flow
    Auth0-->>Client: MCP JWT (aud: {mcp_public_url})

    Client->>MCP: tools/list<br />Authorization: Bearer {mcp_jwt}
    MCP->>Auth0: fetch JWKS (cached)
    Auth0-->>MCP: public keys
    MCP->>MCP: verify signature, expiry, audience<br />extract scopes + lf_staff claim
    MCP-->>Client: tools/list (filtered to caller's scopes)

    User->>Client: invoke get_committee (uid="{uuid}")
    Client->>MCP: tools/call {get_committee}<br />Authorization: Bearer {mcp_jwt}

    MCP->>Auth0: token exchange (RFC 8693)<br />M2M client assertion + {mcp_jwt}
    Auth0-->>MCP: CTE token (carries user identity, cached)

    MCP->>LFX: GET /committees/{uuid}<br />Authorization: Bearer {cte_token}
    LFX->>LFX: verify token + OpenFGA authz<br />(natively, no MCP involvement)
    LFX-->>MCP: committee data
    MCP-->>Client: tool result
```

### Flow 2: End-user → LFX Lens (staff-gated, no access-check)

Representative tool: `query_lfx_lens`

```mermaid
sequenceDiagram
    actor User
    participant Client as MCP Client
    participant MCP as MCP Server
    participant Auth0
    participant Lens as LFX Lens API

    User->>Client: open MCP tool

    Client->>MCP: GET /.well-known/oauth-protected-resource
    MCP-->>Client: auth server URL (Auth0)

    Client->>Auth0: authorization code flow
    Auth0-->>Client: MCP JWT (aud: {mcp_public_url}, lf_staff=true)

    Client->>MCP: tools/list<br />Authorization: Bearer {mcp_jwt}
    MCP->>Auth0: fetch JWKS (cached)
    Auth0-->>MCP: public keys
    MCP->>MCP: verify signature, expiry, audience<br />extract scopes + lf_staff claim
    Note over MCP: query_lfx_lens registered only when<br />read scope (read:all or manage:all) AND staff-equivalent<br />(lf_staff=true here; M2M callers qualify via machine-account marker instead)
    MCP-->>Client: tools/list (includes query_lfx_lens)

    User->>Client: invoke query_lfx_lens (input; project_slugs optional, omitted = LF-wide)
    Client->>MCP: tools/call {query_lfx_lens}<br />Authorization: Bearer {mcp_jwt}

    Note over MCP: staff-equivalence (lf_staff=true or machine-account marker)<br />already verified at registration
    MCP->>Auth0: client_credentials grant<br />audience = Lens API resource server
    Auth0-->>MCP: Lens M2M token (no user identity, cached)

    MCP->>Lens: POST /workflows/.../runs<br />additional_data {"project_slugs": [...]}<br />Authorization: Bearer {lens_m2m_token}
    Lens->>Lens: verify JWT via JWKS
    Lens->>Lens: resolve slugs (unknown -> rejection, no query)
    Lens-->>MCP: response (opens with **scope**)
    MCP-->>Client: tool result (rejection -> IsError)
```

### Flow 3: End-user → MCP-brokered service API (with CTE + access-check)

Representative tool: `send_email`

```mermaid
sequenceDiagram
    actor User
    participant Client as MCP Client
    participant MCP as MCP Server
    participant Auth0
    participant LFX as LFX Self Service API
    participant ONB as Member Onboarding API

    User->>Client: open MCP tool

    Client->>MCP: GET /.well-known/oauth-protected-resource
    MCP-->>Client: auth server URL (Auth0)

    Client->>Auth0: authorization code flow
    Auth0-->>Client: MCP JWT (aud: {mcp_public_url})

    Client->>MCP: tools/list<br />Authorization: Bearer {mcp_jwt}
    MCP->>Auth0: fetch JWKS (cached)
    Auth0-->>MCP: public keys
    MCP->>MCP: verify signature, expiry, audience<br />extract scopes
    MCP-->>Client: tools/list (filtered to caller's scopes)

    User->>Client: invoke send_email (project_slug="tlf", ...)
    Client->>MCP: tools/call {send_email}<br />Authorization: Bearer {mcp_jwt}

    MCP->>Auth0: token exchange (RFC 8693)<br />M2M client assertion + {mcp_jwt}
    Auth0-->>MCP: CTE token (carries user identity, cached)<br />audience = LFX Self Service

    MCP->>LFX: POST /query (resolve slug → UUID)<br />Authorization: Bearer {cte_token}
    LFX-->>MCP: project UUID (cached)

    MCP->>LFX: POST /access-check?v=1<br />project:{uuid}#writer<br />Authorization: Bearer {cte_token}
    Note over MCP,LFX: access-check uses the CTE token so<br />the check is against the end-user's identity
    LFX-->>MCP: access granted / denied

    alt access denied
        MCP-->>Client: error: access denied
    end

    MCP->>Auth0: client_credentials grant<br />audience = Onboarding API resource server
    Auth0-->>MCP: Onboarding M2M token (cached)

    MCP->>ONB: POST /member-onboarding/tools/email/{slug}/send<br />Authorization: Bearer {onboarding_m2m_token}
    ONB->>ONB: verify JWT via JWKS
    ONB-->>MCP: response
    MCP-->>Client: tool result
```

### Flow 4: M2M client → LFX Self Service native pass-through

Representative tool: `search_projects`

```mermaid
sequenceDiagram
    participant Client as M2M Client
    participant Auth0
    participant MCP as MCP Server
    participant LFX as LFX Self Service API

    Client->>Auth0: client_credentials grant<br />audience = MCP API resource server
    Auth0-->>Client: M2M JWT (aud: {mcp_public_url})

    Client->>MCP: tools/list<br />Authorization: Bearer {m2m_jwt}
    MCP->>Auth0: fetch JWKS (cached)
    Auth0-->>MCP: public keys
    MCP->>MCP: verify signature, expiry, audience<br />extract scopes<br />detect M2M (subject ends in @clients)
    MCP-->>Client: tools/list (filtered to token scopes)

    Client->>MCP: tools/call {search_projects}<br />Authorization: Bearer {m2m_jwt}

    MCP->>Auth0: client_credentials grant<br />audience = LFX Self Service resource server
    Auth0-->>MCP: MCP-server M2M token<br />(no user identity, cached)

    MCP->>LFX: GET /projects?...<br />Authorization: Bearer {mcp_m2m_token}
    LFX->>LFX: verify token + OpenFGA authz<br />(natively, MCP server identity)
    LFX-->>MCP: project data
    MCP-->>Client: tool result
```

### Flow 5: M2M client → MCP-brokered service API

Representative tool: `send_email`

```mermaid
sequenceDiagram
    participant Client as M2M Client
    participant Auth0
    participant MCP as MCP Server
    participant LFX as LFX Self Service API<br />(Query Svc + Access Check)
    participant ONB as Member Onboarding API

    Client->>Auth0: client_credentials grant<br />audience = MCP API resource server
    Auth0-->>Client: M2M JWT (aud: {mcp_public_url})

    Client->>MCP: tools/list<br />Authorization: Bearer {m2m_jwt}
    MCP->>Auth0: fetch JWKS (cached)
    Auth0-->>MCP: public keys
    MCP->>MCP: verify signature, expiry, audience<br />extract scopes<br />detect M2M (subject ends in @clients)
    MCP-->>Client: tools/list (filtered to token scopes)

    Client->>MCP: tools/call {send_email}<br />Authorization: Bearer {m2m_jwt}

    MCP->>Auth0: client_credentials grant<br />audience = LFX Self Service resource server
    Auth0-->>MCP: MCP-server M2M token<br />(no user identity, cached)

    MCP->>LFX: POST /query (resolve slug → UUID)<br />Authorization: Bearer {mcp_m2m_token}
    LFX-->>MCP: project UUID (cached)

    MCP->>LFX: POST /access-check?v=1<br />project:{uuid}#writer<br />Authorization: Bearer {mcp_m2m_token}
    Note over MCP,LFX: M2M callers cannot use CTE: access-check uses<br />the MCP-server M2M token (no end-user identity)
    LFX-->>MCP: access granted / denied

    alt access denied
        MCP-->>Client: error: access denied
    end

    MCP->>Auth0: client_credentials grant<br />audience = Onboarding API resource server
    Auth0-->>MCP: Onboarding M2M token (cached)

    MCP->>ONB: POST /member-onboarding/tools/email/{slug}/send<br />Authorization: Bearer {onboarding_m2m_token}
    ONB->>ONB: verify JWT via JWKS
    ONB-->>MCP: response
    MCP-->>Client: tool result
```
