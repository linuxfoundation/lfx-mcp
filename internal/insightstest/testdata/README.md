# Insights response fixtures

The Insights tools are tested against stubs of the Auth0 token endpoint and the
Insights Worker (`internal/insightstest`). The Worker stub answers with the
fixtures in this folder, one per response shape the tools must handle.

Each fixture is a raw HTTP response: a status line, headers, a blank line, then
the body. Lines starting with `#` before the status line are comments. The
fixtures here are hand-made from the linuxfoundation/insights code and tests
that each file's comment names, because there is no Insights API outside prod.

| Fixture                         | Response                                    |
| ------------------------------- | ------------------------------------------- |
| `project_200.http`              | A project, from `GET /v1-alpha/projects/{slug}` |
| `unauthorized_401.http`         | The Worker refusing the bearer              |
| `tier_forbidden_403.http`       | A premium-only endpoint on the basic tier   |
| `project_not_found_404.http`    | An unknown project slug, with `candidates`  |
| `rate_limited_429.http`         | The per-LFID rate limit, with `Retry-After` |
| `upstream_unavailable_503.http` | Tinybird or Postgres down behind the API    |

## Replacing a fixture with a recorded response

A response recorded with `curl -si` replaces a hand-made fixture as is. The
loader accepts curl's `HTTP/2` status line and drops `Content-Length`,
`Content-Encoding`, `Transfer-Encoding` and `Connection`, which stop matching
the body once it is decoded or scrubbed.

```bash
# Your own personal access token, from the Insights API settings. Never commit it.
read -rs LFI_PAT
curl -si -H "Authorization: Bearer $LFI_PAT" \
  https://api.insights.linuxfoundation.org/v1-alpha/projects/kubernetes \
  > internal/insightstest/testdata/project_200.http
```

Before committing a recorded response:

1. Remove headers that identify the request or the caller, such as `cf-ray`,
   `set-cookie`, `report-to`, `nel` and any tracing ID.
2. Check the body holds no token and no personal data (an e-mail address, a
   username). The `401` from the PAT path carries none, but check anyway.
3. Keep the comment block, replacing "Hand-made" with the date and the request
   you recorded.
4. Run `go test ./internal/insightstest/`. `TestFixturesHoldNoSecrets` fails
   on a token, a JWT, an `Authorization` or cookie header, or an e-mail
   address; the other tests check the documented error shape still holds.

The `401` and `403` are the hardest to record with a PAT: the `401` needs a
revoked or malformed token, and the `403` needs an account on the basic tier.
The `503` can't be triggered on purpose, so it stays hand-made.
