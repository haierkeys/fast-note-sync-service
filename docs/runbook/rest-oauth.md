# REST API OAuth

REST OAuth is an opt-in resource-server feature for any HTTP client. It is
independent of any CLI or MCP client implementation. The service validates JWT
access tokens; the configured authorization server remains responsible for
client registration, consent, authorization codes, token issuance and refresh.

## Configuration

Keep the existing OAuth issuer, JWKS, authorization-server and subject-mapping
configuration, and add a separate REST resource:

```yaml
oauth:
  enabled: true
  resource: https://notes.example.com/api/mcp # existing MCP resource
  issuer: https://auth.example.com
  jwks-url: https://auth.example.com/.well-known/jwks.json
  authorization-servers:
    - https://auth.example.com
  subject-mapping:
    mode: email
    claim: email
  rest:
    enabled: true
    resource: https://notes.example.com/api
```

`oauth.rest.enabled` defaults to false. Existing stateful FNS tokens retain their
current authentication, revocation, client, IP, User-Agent, vault and permission
checks, regardless of the MCP-only `allow-static-fns-token` setting.

The REST resource must be an absolute HTTPS URL with a path. Configure the
**authorization server** to issue JWT access tokens with this exact resource as
an audience, and to grant the scopes below. Merely enabling the service option
does not configure the authorization server. Tokens intended only for the MCP
resource are rejected. The REST audience does not inherit `oauth.audience`.
Reverse-proxy prefixes belong in the resource URL (for example `/notes/api`);
the proxy must forward its corresponding well-known metadata path to FNS.

REST shares `issuer`, `jwks-url`, `authorization-servers` and `subject-mapping`
with the existing OAuth configuration. It uses the existing RSA/JWKS JWT verifier,
including expiration and issuer validation. It does **not** inherit MCP's
`default-client`, `default-fns-scope`, `required-scopes` or `scopes-supported`.
REST permissions always come from the verified token's scopes. Subject mapping
selects an existing FNS user; it does not create users. `fixed_uid` and
`email_or_fixed_uid` retain their existing administrator-configured fallback
semantics; email mapping is appropriate for deployments with separate users.

## Discovery and requests

For the example above, REST metadata is published at:

```text
https://notes.example.com/.well-known/oauth-protected-resource/api
```

Configure browser client origins in the existing server CORS allowlist. Allowed
origins can read `WWW-Authenticate` through `Access-Control-Expose-Headers`;
unlisted origins receive no cross-origin access grant.

The generic and MCP metadata endpoints keep their existing behavior. A missing
REST credential receives HTTP 401 with a `WWW-Authenticate: Bearer` challenge
pointing to REST metadata. Clients obtain access tokens from the advertised
authorization server, then send them using `Authorization: Bearer <access_token>`.
OAuth tokens are not accepted through URL query parameters or legacy token headers.
Refresh tokens are exchanged with the authorization server, never with REST data
endpoints. Invalid, expired, wrong-issuer or wrong-audience tokens receive 401;
valid tokens lacking permissions receive 403 `insufficient_scope`. Authentication
errors do not include raw tokens or verifier diagnostics.

## Scope boundaries

| Operations | Required scopes |
| --- | --- |
| GET `/api/vault` | `vaults:read` |
| Read/list notes, links and history; list folder notes | `notes:read` |
| Create folders; clear note recycle bin | `notes:write` |
| Create/update/delete/rename/restore notes, edit frontmatter/content, restore history | Both `notes:read` and `notes:write` |
| Read/list/download attachments; list folder files | `files:read` |
| Clear file recycle bin | `files:write` |
| Upload/delete/rename/restore attachments | Both `files:read` and `files:write` |
| Read/list folders and folder tree | Both `notes:read` and `files:read` |
| Recursively delete a folder | Both `notes:write` and `files:write` |

Scopes are exact: write does not imply read; vault discovery does not grant note
access. Note and file mutations that return data also require read access, since
their responses can reveal existing content or metadata. Folder deletion requires both write scopes because it can delete both
notes and attachments. Scope checks use explicit registered route/method pairs;
new endpoints are denied until explicitly assigned permissions.

OAuth permissions cover data belonging to the mapped FNS user. This version does
not define OAuth per-vault restrictions; stateful FNS token vault restrictions
remain unchanged. Account, sharing, settings, administration, token management
and WebGUI-only routes are unavailable with OAuth, even with all five scopes or
a forged `X-Client: webgui` header. Vault creation/update/deletion remains
WebGUI-only. Data handlers retain their existing user ownership checks.

## Verification

The Go CI workflow runs all package tests and builds the service on GitHub-hosted
runners for pushes and pull requests. It uses the Go version declared in `go.mod`,
caches dependencies/build results, and has read-only repository permissions.
It does not publish releases or deploy the service.

For a targeted check on a suitable development machine, run the configuration,
middleware, verifier and metadata tests:

```sh
go test ./internal/config ./internal/oauth ./internal/middleware ./internal/routers
```

Then verify metadata and the unauthenticated challenge on the deployment. Complete
an authorization flow against its authorization server and verify a permitted
read, a denied write with a read-only token, wrong-resource rejection and expired
token rejection before enabling production clients. The automated tests use local
JWKS and signed tokens; they do not authorize users or modify production data.
