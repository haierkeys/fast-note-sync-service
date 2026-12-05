# FNS OAuth authorization sidecar

The existing deployment's authorization server is maintained here independently
of generic REST resource-server middleware. It supports authorization codes,
public PKCE S256 clients, dynamic registration and rotating refresh tokens.
It proxies FNS after authentication and never embeds CLI-specific identity rules.

Run `node --test oauth-sidecar/security.test.cjs` on a development/CI host. Tests
start isolated HTTP listeners, temporary keys/state and a stub FNS login endpoint;
they never contact production. GitHub CI runs them alongside service tests.

Required deployment: PUBLIC_ORIGIN, UPSTREAM_HOST/PORT, DATA_DIR; RESOURCE_URI
identifies MCP (default `${PUBLIC_ORIGIN}/api/mcp`), REST is `${PUBLIC_ORIGIN}/api`.
Resource requests must match one of these exactly; tokens get one audience.
Persist keys/state privately outside this source tree. Register exact callbacks
for confidential/preconfigured clients: an empty callback list grants no access.
Public clients must use S256. Existing scopes/refresh records are validated at
load and on every exchange; legacy refresh records without an absolute session
expiry are invalidated. Back up state privately before migration.

When deploying the security migration, rotate signing keys and invalidate old
refresh tokens. Service configuration must map actual users (email), and MCP
permissions must be constrained by JWT scopes rather than fixed read/write grants.
A rollback must not restore vulnerable signing behavior or old compromised keys.

Device clients register as public clients with `grant_types` containing
`urn:ietf:params:oauth:grant-type:device_code` and optionally `refresh_token`.
They POST `client_id`, exact `resource` and `scope` to `/oauth/device/code`,
show the returned verification URI and short code, and poll `/oauth/token`
with the device grant, `client_id`, and `device_code` at the returned interval.
The browser shows the client, resource and scopes before FNS login and consent.
Codes and browser sessions are held in memory and expire after ten minutes; a
sidecar restart invalidates pending requests. Pollers must handle
`authorization_pending`, `slow_down`, `access_denied` and `expired_token`.
