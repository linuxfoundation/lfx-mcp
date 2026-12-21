# LFX MCP Server

A [Model Context Protocol](https://modelcontextprotocol.io/) (MCP) server that connects AI assistants to the Linux Foundation's LFX platform.

## Features

- **Explore projects** — Search and retrieve details for Linux Foundation projects
- **Manage committees** — Search, create, update, and delete project committees and their members
- **Work with mailing lists** — Search project mailing lists and their subscribers
- **Track project meetings** — Find upcoming meetings, registrants, past participants, and AI-generated summaries
- **Query membership** — Search project memberships by tier, status, organization, and more; get and manage key contacts
- **Analyze data with LFX Lens** — Compare and report on project activities and contributions over time
- **Read LFX Insights metrics** — Project and collection health from the LFX Insights API, as the signed-in user (on trial; see [LFX Insights](#lfx-insights))
- ... and more!

## Connecting to the LFX MCP Server

The LFX MCP Server is available as a hosted, production service at:

```text
https://mcp.lfx.dev/mcp
```

You sign in through LFX with your Linux Foundation account (LFID) the first time you connect. Sign-in succeeds only when your account has been enabled for MCP access and you use one of the supported clients below; Linux Foundation staff accounts are enabled already, and everyone else can request access as described in [Using the LFX MCP Server as a community member](docs/community-access.md). After sign-in, what you can see and do follows your LFX permissions; some analytics tools are available only to Linux Foundation staff (see [LFX Lens](#lfx-lens)).

**The following clients are set up to work with the LFX MCP Server.** Client-specific instructions (menu paths, settings names, etc.) are subject to change as vendors update their products; consult the client's own documentation if the steps below no longer match what you see. Please file an issue to request additional client support.

Running the server locally in stdio mode is also supported for development and debugging; see [Local (stdio) mode](#local-stdio-mode) below.

### Goose

#### GUI (one-click install)

Copy-paste into your browser location bar:

```text
goose://extension?url=https%3A%2F%2Fmcp.lfx.dev%2Fmcp&type=streamable_http&id=lfx&name=LFX&description=LFX%20MCP%20Server
```

Start a new chat and Goose will open a browser window for LFID login.

#### CLI

1. Run `goose configure`.
2. Select **Add Extension** → **Remote Extension (Streamable HTTP)**.
3. Enter `LFX` as the name.
4. Enter `https://mcp.lfx.dev/mcp` as the URI.
5. Enter `300` for the timeout.
6. Enter `LFX MCP Server` as the description.
7. Select **No** for adding custom headers.

After it acknowledges that your configuration was saved, running `goose` will open a browser window for LFID login.

### OpenCode v1

*OpenCode v1 requires a client ID. The following client ID only works with OpenCode v1.*

Add the following to your `~/.config/opencode/opencode.json`:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "lfx-mcp-server": {
      "type": "remote",
      "url": "https://mcp.lfx.dev/mcp",
      "enabled": true,
      "oauth": {
        "clientId": "LnBd9qGpwjXNs26aZxeXSkTCs0ac4zgM"
      }
    }
  }
}
```

See the [OpenCode v1 MCP documentation](https://opencode.ai/docs/mcp-servers) for more details.

### OpenCode v2

OpenCode v2 supports Client ID Metadata Documents (CIMD), so no client ID is needed. Add the following to your `~/.config/opencode/opencode.json`:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "lfx": {
        "type": "remote",
        "url": "https://mcp.lfx.dev/mcp"
      }
    }
  }
}
```

See the [OpenCode v2 MCP documentation](https://opencode.ai/v2/docs/mcp-servers) for more details.

### Zed

In Zed, open the Agent panel settings (ellipsis button) → **Add Custom Server** → **Remote**. Enter the following:

```json
{
  "lfx": {
    "url": "https://mcp.lfx.dev/mcp"
  }
}
```

Click **Add Server** → **Authenticate** to open a browser window for LFID login.

### Claude (LF enterprise)

If you use the Linux Foundation's enterprise Claude.ai organization, the LFX MCP Server is already provisioned as a connector in both Claude Desktop and Claude Code.

#### Claude Desktop

1. From the sidebar, select **Customize** → **Connectors**.
2. Find **LFX** in the list.
3. Click **Connect** and sign in with your LFID.

#### Claude Code

Run `/mcp` inside Claude Code and select **claude.ai LFX** → **Authenticate**. Claude Code will open a browser window for LFID login.

### Claude Desktop (personal account)

1. From the sidebar, select **Customize** → **Connectors**.
2. Use the **+** button and select **Add Custom Connector**.
3. Enter **LFX** and the URL `https://mcp.lfx.dev/mcp`.
4. Press **Add**, then **Connect** and sign in with your LFID.

### Claude Code (personal account)

```bash
claude mcp add --transport http lfx https://mcp.lfx.dev/mcp
```

Run `/mcp` inside Claude Code and select **lfx** → **Authenticate**. Claude Code will open a browser for LFID login.

### Visual Studio Code

Run **MCP: Open User Configuration** to open the `mcp.json` file to add the LFX MCP server in your user-level config:

```json
{
  "servers": {
    "lfx": {
      "type": "http",
      "url": "https://mcp.lfx.dev/mcp"
    }
  }
}
```

VS Code will prompt you to trust the server, then open a browser window for Linux Foundation SSO.

### Cursor

*Cursor requires a client ID. The following client ID only works with Cursor.*

Add the following to your `~/.cursor/mcp.json`:

```json
{
  "mcpServers": {
    "lfx": {
      "url": "https://mcp.lfx.dev/mcp",
      "auth": {
        "CLIENT_ID": "HwGWwUy4uvqVQYDsuXb9IVamzcUhdZj5"
      }
    }
  }
}
```

### ChatGPT

*Must have a plan that supports Developer mode and MCP access.*

1. In ChatGPT, navigate to **Plugins → MCP → Add server**.
2. Enter **LFX** as the name.
3. Select **Streamable HTTP** as the type.
4. Enter `https://mcp.lfx.dev/mcp` as the URL.
5. Hit **Save**, then click the **Authenticate** button from the Servers list to open a browser window for LFID login.

### Additional clients (via mcp-remote)

If your MCP client is not listed here, you may try using [mcp-remote](https://github.com/geelen/mcp-remote) as a local proxy.

*The client ID shown here is only for embedding mcp-remote as a proxy and does not support direct MCP client use.*

The port `3334` is required so that the OAuth callback URL matches the registered client. Please refer to your client's documentation for the exact configuration syntax.

```json
{
  "mcpServers": {
    "lfx": {
      "command": "npx",
      "args": [
        "mcp-remote",
        "https://mcp.lfx.dev/mcp",
        "3334",
        "--static-oauth-client-info",
        "{\"client_id\":\"tjrXD5ZJORf6rpngMSRqqPmf3W1bnHEV\"}"
      ]
    }
  }
}
```

A browser window will open for authentication on first use. To re-authenticate, clear cached credentials with:

```bash
rm -rf ~/.mcp-auth
```

### MCP Inspector

*MCP Inspector requires a client ID. The following client ID only works with MCP Inspector.*

Add the following to your `~/.mcp-inspector/mcp.json`:

```json
{
  "mcpServers": {
    "lfx": {
      "type": "streamable-http",
      "url": "https://mcp.lfx.dev/mcp",
      "oauth": {
        "clientId": "4ibLLbnz9kwMEcE3RUCUH51F0RS3Hx3O"
      }
    }
  }
}
```

Run:

```bash
npx @modelcontextprotocol/inspector
```

### Local (stdio) mode

The server can run locally over stdio, authenticating with a bearer token supplied directly by the operator instead of the normal SSO, client-token-exchange (CTE), or M2M flows used in HTTP mode. This is intended to be used together with [`lfx-cli`](https://github.com/linuxfoundation/lfx-cli), which mints and refreshes that token on your behalf:

```bash
# Log in once (interactive device-code flow).
lfx auth login

# Run the server in stdio mode, passing a fresh token from lfx-cli.
LFXMCP_LFX_TOKEN="$(lfx auth token)" \
  LFXMCP_LFX_API_URL="https://lfx-api.v2.cluster.lfx.dev" \
  ./bin/lfx-mcp-server -mode=stdio
```

Notes:

- `lfx_token`/`LFXMCP_LFX_TOKEN` is only accepted in stdio mode; the server refuses to start in HTTP mode with it set, since HTTP mode is a shared, multi-tenant surface and a single static token must never be used to answer requests for arbitrary callers.
- The token is used as-is for all LFX API calls — no token exchange, CTE, or M2M grant is performed for it. M2M flows to non-LFX downstream services (e.g. LFX Lens) are unaffected and continue to use their own configured client credentials.
- The server reads the token's expiry without verifying its signature — no authorization decision is ever made from this unverified peek; the LFX API itself independently verifies and authorizes every call — and refuses to start if it has already expired. Otherwise, the server automatically stops when the token expires; run it under a supervisor loop that re-invokes `lfx auth token` and restarts the server so the token stays fresh.
- The server also warns (without refusing to start) if the token's `aud` claim doesn't appear to match `-lfx_api_url`/`LFXMCP_LFX_API_URL`, since a mismatched audience would otherwise only surface as a confusing 401 on the first LFX API call.
- Because there is no MCP-level OAuth in stdio mode, all tools enabled via `-tools`/`LFXMCP_TOOLS` are registered without the read/manage scope gating that applies to HTTP mode.
- The [LFX Insights](#lfx-insights) tools are the exception: they act only as a signed-in user, so stdio mode lists them only with a personal access token (`insights_token`, local development only; see below).
- The `user_info` tool also accepts `-lfx_token`/`LFXMCP_LFX_TOKEN` as its `/userinfo` bearer in stdio mode (the LF identity provider issues it with `openid profile email` scope, which `/userinfo` accepts regardless of the token's LFX API audience).
- The LF account tools need `-nats_url`/`LFXMCP_NATS_URL`, the address of the LFX platform message bus, which is reachable only from inside the platform. Without it the server starts and those two tools answer that the lookup is not configured.

#### LFX Insights tools with a personal access token (local development only)

In HTTP mode the Insights tools exchange the signed-in user's MCP token for an Insights token. Stdio mode has no signed-in user, and dev and staging have no Insights API, so for local development the server can send your own Insights personal access token (`lfi_...`) to the prod Insights API instead. Create the token in [LFX Self-Serve Developer Settings](https://app.lfx.dev/settings) for the **Insights** audience; only a key contact of an organization with an active LFX membership can create one ([Insights authentication](https://insights.linuxfoundation.org/docs/api/authentication)).

```bash
LFXMCP_INSIGHTS_TOKEN="lfi_..." \
  LFXMCP_INSIGHTS_API_URL="https://api.insights.linuxfoundation.org" \
  LFXMCP_TOOLS="query_lfx_insights,explore_lfx_insights" \
  LFXMCP_SUITES="insights-tools" \
  ./bin/lfx-mcp-server -mode=stdio
```

- `suites`/`LFXMCP_SUITES` selects the [tool suites](#tool-suites-tools-on-trial) a stdio server lists, since stdio has no URL or header to select them with; the Insights tools are in `insights-tools`. The server refuses to start with it in HTTP mode, where each connection selects its own.
- `insights_token`/`LFXMCP_INSIGHTS_TOKEN` is for local development only. The server refuses to start with it in HTTP mode, or without `insights_api_url`, and logs a warning when it starts with it in stdio mode.
- The token is sent as-is as the bearer on every Insights API call; the Insights gateway exchanges it and applies your own tier and rate limit. The MCP's own Auth0 token exchange is not exercised.
- The token is never logged, and `-debug_traffic` redacts the `Authorization` header.
- Every call runs as you, so only use it with clients and prompts you'd trust with your own Insights access.

### Tool suites (tools on trial)

Some tools are tried by the people who install them before every caller sees them. Such a tool
belongs to a **suite**, and it is listed only when your connection names its suite. Every other
tool is listed whether or not you name a suite, so naming one only adds tools.

| Suite | Tools |
|---|---|
| `insights-tools` | The [LFX Insights](#lfx-insights) tools (`explore_lfx_insights`, `query_lfx_insights`), while they are tried |

Name a suite by adding `suites` to the server URL, several separated by commas:

```text
https://mcp.lfx.dev/mcp?suites=insights-tools
```

- **Claude Desktop and Claude.ai (personal account):** add a custom connector with that URL
  (see [above](#claude-desktop-personal-account)). To add or drop a suite later, remove the
  connector and add it again with the new URL.
- **Claude Cowork:** Cowork uses the connectors of your Claude account, so a connector added
  with a suite's URL as above is available there too.
- **Claude Code:** quote the URL, or keep the plain URL and send a header instead:

  ```bash
  claude mcp add --transport http lfx-insights "https://mcp.lfx.dev/mcp?suites=insights-tools"
  claude mcp add --transport http lfx https://mcp.lfx.dev/mcp --header "X-LFX-MCP-Suites: insights-tools"
  ```

- **Local (stdio) mode:** set `-suites`/`LFXMCP_SUITES` to the same comma-separated names.
- **Clients that can't change the URL:** send the `X-LFX-MCP-Suites` header, with the same
  comma-separated names.
- **Other clients** (Goose, OpenCode, Zed, Visual Studio Code, Cursor, ChatGPT, mcp-remote, MCP
  Inspector): use the suite's URL wherever their section above uses `https://mcp.lfx.dev/mcp`.
- **LF enterprise Claude organization:** the provisioned **LFX** connector uses the plain URL.
  Where adding custom connectors is turned off for members, an organization admin can add a
  connector with a suite's URL.

A suite only decides which tools are listed. Each tool still needs your sign-in and permissions,
exactly as without the suite. A name that is no suite is ignored, so a URL that names a suite
whose tools have since moved into the normal list keeps working.

## Available Tools

People data (group members, meeting registrants, past meeting participants and the people fields of
meeting and meeting attachment records) is returned to non-staff callers as LFX Self Serve shows it to them on screen; LF
staff, machine and API-key callers get the records as the services return them. Mailing-list
members are returned to non-staff callers only for the lists they manage or audit, plus their own
subscriptions on any list: this follows the platform's intended rule, which is stricter than what
LFX Self Serve shows today. Member
records, membership key contacts, org committee seats and project settings are not under this
rule yet and are returned as the services return them, pending product decisions.

### Projects

| Tool              | Description                                                   |
|-------------------|---------------------------------------------------------------|
| `search_projects` | Search LFX projects by name (typeahead), exact slug or exact name, optionally scoped to a parent or legal parent; include_total returns the count of indexed, caller-visible projects |
| `get_project`     | Get a project's base info and settings by UID                 |

### Resource Counts

| Tool                  | Description |
|-----------------------|-------------|
| `count_lfx_resources` | Count indexed LFX v2 records (meetings, participants, attachments, committees, members, projects) visible to the caller; complete=false means a lower bound |

### Committees

| Tool                        | Description                                                                               |
|-----------------------------|-------------------------------------------------------------------------------------------|
| `search_committees`         | Search for committees by name; optionally filter by project                               |
| `get_committee`             | Get a committee's base info and settings by UID                                           |
| `create_committee`          | Create a new committee under a project                                                    |
| `update_committee`          | Update a committee's base information                                                     |
| `update_committee_settings` | Update a committee's settings (visibility, email requirements, meeting attendee defaults) |
| `delete_committee`          | Delete a committee by UID                                                                 |
| `search_committee_members`  | Search committee members; filter by committee, project, organization name, or name        |
| `get_committee_member`      | Get a specific committee member by committee and member UID                               |
| `create_committee_member`   | Add a new member to a committee                                                           |
| `update_committee_member`   | Update an existing committee member's information                                         |
| `delete_committee_member`   | Remove a member from a committee                                                          |
| `get_org_committee_seats`   | Summarise an organisation's committee seats across a foundation and its direct child projects; filter by category, optionally list the seats (seats, not the membership's contact of record); include_membership_contacts adds the membership contacts of record and a per-project representation pairing |
| `audit_committee_coverage`  | Audit a foundation and its direct child projects for committees onboarded into LFX v2, visible member counts per committee, and projects with active memberships but no committee or an empty board |

### Mailing Lists

| Tool                          | Description                                                    |
|-------------------------------|----------------------------------------------------------------|
| `search_mailing_lists`        | Search for mailing lists by name; optionally filter by project |
| `get_mailing_list`            | Get a mailing list's base info and settings by UID             |
| `get_mailing_list_service`    | Get a mailing list service's base info and settings by UID     |
| `search_mailing_list_members` | Search mailing list members; filter by list, project, or name  |
| `get_mailing_list_member`     | Get a specific mailing list member by list and member UID      |

### Members

| Tool                            | Description                                                                           |
|---------------------------------|---------------------------------------------------------------------------------------|
| `search_members`                | Search and filter members (memberships) by project, tier, status, or B2B organization |
| `get_member_membership`         | Get a single membership by membership UID                                             |
| `get_membership_key_contacts`   | Get a membership's key contacts (contacts of record, not committee seats)             |
| `get_membership_key_contact`    | Get a single key contact by membership UID and contact UID                            |
| `create_membership_key_contact` | Add a key contact to a membership                                                     |
| `update_membership_key_contact` | Update an existing key contact on a membership                                        |
| `delete_membership_key_contact` | Remove a key contact from a membership                                                |

### Meetings

| Tool                         | Description                                                       |
|------------------------------|-------------------------------------------------------------------|
| `search_meetings`            | Search meetings by project, committee, date; upcoming occurrences; only_mine for the caller's own meetings, as in LFX Self Serve's My Meetings |
| `get_meeting`                | Get a meeting by UID                                              |
| `create_meeting`             | Schedule a one-time or recurring meeting under a project, optionally inviting committees |
| `update_meeting`             | Update a meeting; omitted fields keep their value, attendee sharing aside (whole series for recurring meetings) |
| `delete_meeting`             | Delete (cancel) a meeting and all its occurrences                 |
| `add_meeting_registrant`     | Invite one person to a meeting by email; LFX sends them the invite |
| `search_meeting_registrants` | Search meeting registrants; filter by meeting, committee, project (non-staff callers: per meeting) |
| `get_meeting_registrant`     | Get a meeting registrant by UID                                   |

`create_meeting` and `update_meeting` apply the attendee-sharing rule LFX
Self Serve applies when it saves a meeting: a Board meeting does not share
its guest list, a meeting that stops being a Board meeting starts with
sharing off unless the update sets `show_meeting_attendees`, and a new
restricted meeting shares it only when asked. The result shows the saved
value, and says so when a request to share was not kept.

`update_meeting` reads the meeting before it writes it back. If the meeting
service returns a field this server version does not know, the update is
refused and nothing is written: upgrade the server and try again.

### Past Meeting Data

| Tool                               | Description                                                             |
|------------------------------------|-------------------------------------------------------------------------|
| `search_past_meetings`             | Search past meetings; filter by project, committee, date range; only_mine for the past meetings the caller was invited to or attended, as in LFX Self Serve's My Meetings |
| `get_past_meeting`                 | Get a past meeting by UID, with its recording, transcript and a materials list (AI summary and attachments) |
| `search_past_meeting_participants` | Search past meeting participants; filter by meeting, committee, project, date range (non-staff callers: per past meeting, or a date range), attended_only or organisation name; count_only returns record counts; people are de-duplicated by identity like LFX Self Serve (dedupe=false returns raw records) |
| `get_past_meeting_participant`     | Get a past meeting participant by UID                                   |
| `search_past_meeting_summaries`    | Search past meeting summaries; filter by meeting, project, name         |
| `search_meeting_attachments`       | Search files and links attached to upcoming or past meetings (meeting_kind); scoped to a meeting or a project; download links are not returned |
| `read_meeting_material`            | Read one page of a past meeting's transcript, its AI summary or a file attachment's text (kind and material_uid as `get_past_meeting` lists them); paged by the meeting service with next_offset |

### Discord

| Tool                      | Description                                              |
|---------------------------|----------------------------------------------------------|
| `list_discord_roles`      | List all roles in a project's Discord guild              |
| `find_discord_role`       | Find a Discord role by name                              |
| `find_discord_user`       | Find a Discord guild member by name and optional email   |
| `check_discord_user_role` | Check whether a Discord user already has a specific role |
| `assign_discord_role`     | Assign a Discord role to a user                          |

### Email

| Tool                   | Description                                      |
|------------------------|--------------------------------------------------|
| `list_email_templates` | List all available email templates for a project |
| `send_email`           | Send a templated email via LFX mail servers      |

### LFX Lens

These tools are available only to Linux Foundation staff; they do not appear in the tool list for other accounts.

| Tool                         | Description                                                                                           |
|------------------------------|-------------------------------------------------------------------------------------------------------|
| `query_lfx_lens`             | Ask natural-language questions about a project's data (events, contributors, health, value, and more) |
| `explore_lfx_semantic_layer` | Discover Insights metrics and the dimensions available to them                                        |
| `query_lfx_semantic_layer`   | Run a metric query against the Insights Semantic Layer (filter, group, rank, trend)                   |
| `query_lfx_standard_metrics` | Run a governed standard metric over LFX data, scoped by project, organization and dates |
| `search_social_listening_mentions` | Search, filter and read social listening posts/mentions across social media and community sources, including full post text |
| `get_social_listening_analytics` | Run social listening analytics: mention counts, sentiment trends and top-N leaderboards by project, platform, author, keyword or AI tag |
| `read_lfx_semantic_layer_guidance` | Read the agent guidance for the semantic layer and lens tools (routing, query syntax, scoping, recipes) |
| `read_lfx_standard_metrics_guidance` | Read the agent guidance for the standard metrics (inventory, scoping, how to read results) |

### LFX Insights

These tools are listed only when the deployment sets `insights_api_url`/`LFXMCP_INSIGHTS_API_URL` and a connection selects the `insights-tools` [suite](#tool-suites-tools-on-trial) (`https://mcp.lfx.dev/mcp?suites=insights-tools`). They call the LFX Insights API as the signed-in user, so answers follow that user's Insights access; they do not appear for API-key or machine-account callers. Stdio mode has no signed-in user, so it lists them only with a personal access token (`insights_token`, local development only; see [LFX Insights tools with a personal access token](#lfx-insights-tools-with-a-personal-access-token-local-development-only)).

| Tool                   | Description                                                                                          |
|------------------------|------------------------------------------------------------------------------------------------------|
| `explore_lfx_insights` | List the Insights API endpoints, their parameters and metric definitions                             |
| `query_lfx_insights`   | Read project and collection health metrics from the Insights API, for explicit dates                 |

Which source answers which question follows [ADR-0028](https://github.com/linuxfoundation/insights/blob/main/api/docs/arch/adr/0028-insights-data-in-the-lfx-mcp.md): each question has one source, chosen by what it is about. For LF staff, the warehouse tools (standard metrics, semantic layer, `query_lfx_lens`) answer activity on LF projects and foundations, memberships, Salesforce accounts, events, training and meetings. The Insights tools answer collections, one project's health score, badges, security, packages, development metrics such as pull requests and review times, contributor retention, the OSS Index, projects outside the LF, and anything asked of Insights by name. For everyone else the Insights tools are the only source. For a foundation, Insights uses its curated collection: the project with the foundation's slug holds only the foundation's own repositories. Answers name their source and window. They show both sources' figures together only when asked for both, each labelled, and explain a difference between the sources only when asked, as a difference in concept: a collection is not a foundation, and an organization in Insights is a CDP organization, not a Salesforce account. Staff read this routing at the top of the guidance tools whenever `query_lfx_insights` is listed in the same connection; without it, the guidance is unchanged.

Projects and collections are named by their Insights slug, which can differ from the project's name: Kubernetes is `k8s`, as in `/projects/k8s`. The server matches projects by slug only and translates no LFX project name or ID into a slug; to find a slug, search the Insights `/projects` endpoint by name (`search`). Metric endpoints answer a slug Insights does not know with zero counts or null fields, not an error, so confirm a slug before reading its metrics. Only the project lookup, `/projects/{slug}`, reports an unknown slug: `query_lfx_insights` then returns the close project slugs Insights suggests, with their names. It never retries on its own: the caller picks a slug and calls again.

- **Deployment:** an HTTP server also needs `insights_api_audience`/`LFXMCP_INSIGHTS_API_AUDIENCE`, the audience it exchanges the user's token for; without it the tools are not listed.
- **Periods** are whole UTC days: `start_date` is inclusive and `end_date` exclusive (the day after the last day counted). Without them the period is the 12 months before today; today is left out because its data is still arriving.
- **Organization endpoints** need an LFX membership (the [premium tier](https://insights.linuxfoundation.org/docs/api/authentication#what-determines-your-rate-limit)). Without one, the tool says so instead of returning data.
- **Rate limit:** Insights limits each user per second, and the limit is shared with that user's own Insights API tokens. Make calls one at a time; when the limit is hit, the tool says how long to wait.
- **Size:** a response over 64 KiB is cut, and the result says so with ways to narrow the query. The server reads at most 8 MiB of any Insights reply.

### B2B Organizations

| Tool              | Description                                |
|-------------------|--------------------------------------------|
| `search_b2b_orgs` | Search B2B organizations by name or domain |

### LF Accounts

These tools are available only to signed-in Linux Foundation staff and contractor accounts; they do not appear in the tool list for other accounts.

| Tool                 | Description                                                                                                                                                                                                   |
|----------------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `search_lf_accounts` | Find step: resolve a name or an e-mail address to LF usernames, when the username is not known                                                                                                                |
| `get_lf_account`     | Retrieve step: get one LF account by its exact LF username: display name, e-mails, linked logins, organization, job title, country, the administrator block, the sign-in block and the meeting-invite address |

### Utility

| Tool        | Description                                         |
|-------------|------------------------------------------------------|
| `user_info` | Get the authenticated user's OpenID Connect profile |

## License

Copyright The Linux Foundation and each contributor to LFX.

This project's source code is licensed under the MIT License. A copy of the
license is available in LICENSE.

This project's documentation is licensed under the Creative Commons Attribution
4.0 International License \(CC-BY-4.0\). A copy of the license is available in
LICENSE-docs.
