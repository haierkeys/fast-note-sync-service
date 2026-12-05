'use strict';

const crypto = require('crypto');
const fs = require('fs');
const http = require('http');
const net = require('net');
const path = require('path');

const LISTEN_PORT = Number(process.env.LISTEN_PORT || 9000);
const UPSTREAM_HOST = process.env.UPSTREAM_HOST || 'fast-note-sync';
const UPSTREAM_PORT = Number(process.env.UPSTREAM_PORT || 9000);
const PUBLIC_ORIGIN = (process.env.PUBLIC_ORIGIN || 'https://obsidian.sercypress.cn').replace(/\/+$/, '');
const RESOURCE_URI = (process.env.RESOURCE_URI || `${PUBLIC_ORIGIN}/api/mcp`).replace(/\/+$/, '');
const DATA_DIR = process.env.DATA_DIR || '/app/data';
const DEFAULT_CLIENT_ID = process.env.DEFAULT_CLIENT_ID || 'fns-gemini-web';
const DEFAULT_SCOPES = ['notes:read', 'notes:write', 'files:read', 'files:write', 'vaults:read'];
const ACCESS_TOKEN_TTL_SEC = Number(process.env.ACCESS_TOKEN_TTL_SEC || 86400);
const REFRESH_TOKEN_TTL_SEC = Number(process.env.REFRESH_TOKEN_TTL_SEC || 90 * 86400);
const DEVICE_GRANT = 'urn:ietf:params:oauth:grant-type:device_code';
const DEVICE_TTL_MS = 10 * 60 * 1000;
const DEVICE_INTERVAL_SEC = 5;
const AUTH_CODE_TTL_MS = 5 * 60 * 1000;
const KEY_ID = 'fns-oauth-key-' + crypto.randomBytes(12).toString('hex');
const REST_RESOURCE_URI = `${PUBLIC_ORIGIN}/api`;
const ALLOWED_RESOURCES = new Set([RESOURCE_URI, REST_RESOURCE_URI]);
const MAX_CLIENTS = 1000;
const MAX_SESSION_SEC = 90 * 86400;

fs.mkdirSync(DATA_DIR, { recursive: true, mode: 0o700 });

const KEYS_FILE = path.join(DATA_DIR, 'keys.json');
const STATE_FILE = path.join(DATA_DIR, 'state.json');
const ASSETS_DIR = path.join(__dirname, 'assets');

const STATIC_ICONS = new Map(
  [
    ['/favicon.ico', { file: 'favicon.ico', contentType: 'image/x-icon' }],
    ['/favicon.png', { file: 'favicon.png', contentType: 'image/png' }],
    ['/apple-touch-icon.png', { file: 'apple-touch-icon.png', contentType: 'image/png' }],
    ['/favicon.svg', { file: 'favicon.svg', contentType: 'image/svg+xml' }],
  ].map(([route, meta]) => {
    const body = fs.readFileSync(path.join(ASSETS_DIR, meta.file));
    return [route, { contentType: meta.contentType, body }];
  })
);

function writePrivateJson(filePath, data) {
  const tmpPath = `${filePath}.tmp`;
  fs.writeFileSync(tmpPath, JSON.stringify(data, null, 2) + '\n', { mode: 0o600 });
  fs.chmodSync(tmpPath, 0o600);
  fs.renameSync(tmpPath, filePath);
}

function loadOrCreateKeys() {
  if (fs.existsSync(KEYS_FILE)) {
    const parsed = JSON.parse(fs.readFileSync(KEYS_FILE, 'utf8'));
    if (parsed && parsed.privateKeyPem && parsed.jwk) {
      return parsed;
    }
  }
  const { publicKey, privateKey } = crypto.generateKeyPairSync('rsa', {
    modulusLength: 2048,
    publicKeyEncoding: { type: 'spki', format: 'pem' },
    privateKeyEncoding: { type: 'pkcs8', format: 'pem' },
  });
  const pubObj = crypto.createPublicKey(publicKey);
  const jwkRaw = pubObj.export({ format: 'jwk' });
  const keys = {
    kid: KEY_ID,
    privateKeyPem: privateKey,
    publicKeyPem: publicKey,
    jwk: {
      kty: jwkRaw.kty,
      kid: KEY_ID,
      use: 'sig',
      alg: 'RS256',
      n: jwkRaw.n,
      e: jwkRaw.e,
    },
  };
  writePrivateJson(KEYS_FILE, keys);
  return keys;
}

function ownRecord(dictionary, key) {
  return typeof key === 'string' && Object.hasOwn(dictionary, key) ? dictionary[key] : null;
}

function validClient(client, id) {
  return client && typeof client === 'object' && !Array.isArray(client) &&
    typeof id === 'string' && id.length > 0 && client.client_id === id &&
    ['none', 'client_secret_post', 'client_secret_basic'].includes(client.token_endpoint_auth_method) &&
    (client.token_endpoint_auth_method === 'none' ||
      (typeof client.client_secret === 'string' && client.client_secret.length >= 32)) &&
    Array.isArray(client.redirect_uris) && client.redirect_uris.every(isValidRedirectUri) &&
    typeof client.scope === 'string' && validScope(client.scope) &&
    Array.isArray(client.grant_types) && client.grant_types.length > 0 && client.grant_types.every(g => ['authorization_code', 'refresh_token', DEVICE_GRANT].includes(g)) && (client.grant_types.includes('authorization_code') || client.grant_types.includes(DEVICE_GRANT));
}

function validScope(scope) {
  if (typeof scope !== 'string' || !scope.trim()) return false;
  return scope.trim().split(/\s+/).every(s => DEFAULT_SCOPES.includes(s));
}

function validGrant(grant) {
  return grant && typeof grant === 'object' && !Array.isArray(grant) &&
    typeof grant.client_id === 'string' && Number.isSafeInteger(grant.uid) && grant.uid > 0 &&
    typeof grant.email === 'string' && grant.email.length > 0 &&
    validScope(grant.scope) && ALLOWED_RESOURCES.has(grant.resource) &&
    Number.isFinite(grant.expiresAt) && grant.expiresAt > Math.floor(Date.now() / 1000) &&
    Number.isFinite(grant.sessionExpiresAt) && grant.sessionExpiresAt > Math.floor(Date.now() / 1000);
}

function loadOrCreateState() {
  const state = { clients: Object.create(null), refreshTokens: Object.create(null) };
  if (fs.existsSync(STATE_FILE)) {
    // Fail closed on unreadable state rather than silently replacing identities.
    const parsed = JSON.parse(fs.readFileSync(STATE_FILE, 'utf8'));
    for (const [id, client] of Object.entries(parsed.clients || {})) {
      // Legacy clients can keep their ID/secret, but not unrestricted callbacks.
      if (client && typeof client === 'object' && !client.scope) client.scope = DEFAULT_SCOPES.join(' ');
      if (validClient(client, id)) state.clients[id] = client;
    }
    for (const [token, grant] of Object.entries(parsed.refreshTokens || {})) {
      const client = ownRecord(state.clients, grant && grant.client_id);
      if (token.length >= 32 && validGrant(grant) && validClient(client, grant.client_id)) state.refreshTokens[token] = grant;
    }
  }
  if (!ownRecord(state.clients, DEFAULT_CLIENT_ID)) {
    state.clients[DEFAULT_CLIENT_ID] = {
      client_id: DEFAULT_CLIENT_ID,
      client_secret: crypto.randomBytes(32).toString('base64url'),
      client_name: 'Preconfigured MCP client', redirect_uris: [],
      grant_types: ['authorization_code', 'refresh_token'], response_types: ['code'],
      token_endpoint_auth_method: 'client_secret_post', is_preconfigured: true,
      scope: DEFAULT_SCOPES.join(' '), created_at: Math.floor(Date.now() / 1000),
    };
  }
  writePrivateJson(STATE_FILE, state);
  return state;
}

const KEYS = loadOrCreateKeys();
const STATE = loadOrCreateState();
const authCodes = new Map();
const deviceCodes = new Map();
const deviceSessions = new Map();
const deviceAttempts = new Map();

function saveState() {
  const nowSec = Math.floor(Date.now() / 1000);
  for (const [token, entry] of Object.entries(STATE.refreshTokens)) {
    if (!validGrant(entry) || entry.expiresAt <= nowSec) {
      delete STATE.refreshTokens[token];
    }
  }
  writePrivateJson(STATE_FILE, STATE);
}

function pruneAuthCodes() {
  const now = Date.now();
  for (const [code, entry] of authCodes.entries()) {
    if (!entry || entry.expiresAt <= now) {
      authCodes.delete(code);
    }
  }
}

function escapeHtml(str) {
  return String(str == null ? '' : str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function setCorsHeaders(res) {
  res.setHeader('Access-Control-Allow-Origin', '*');
  res.setHeader('Access-Control-Allow-Methods', 'GET, POST, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Authorization, Content-Type, Accept, MCP-Protocol-Version, Mcp-Session-Id');
}

function sendJson(res, statusCode, payload, extraHeaders = {}, headOnly = false) {
  setCorsHeaders(res);
  const body = JSON.stringify(payload);
  res.writeHead(statusCode, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(body),
    ...extraHeaders,
  });
  res.end(headOnly ? undefined : body);
}

function sendHtml(res, statusCode, html) {
  res.writeHead(statusCode, {
    'Content-Type': 'text/html; charset=utf-8',
    'Cache-Control': 'no-store',
    'Pragma': 'no-cache',
    'X-Frame-Options': 'DENY',
    'Content-Length': Buffer.byteLength(html),
  });
  res.end(html);
}

function readBody(req, maxBytes = 1024 * 1024) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let total = 0;
    req.on('data', (chunk) => {
      total += chunk.length;
      if (total > maxBytes) {
        req.destroy();
        reject(new Error('Request body too large'));
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
    req.on('error', reject);
  });
}

function parseFormOrJson(req, rawBody) {
  const ct = String(req.headers['content-type'] || '').toLowerCase();
  if (ct.includes('application/json')) {
    return rawBody ? JSON.parse(rawBody) : {};
  }
  const params = new URLSearchParams(rawBody);
  const result = {};
  for (const [k, v] of params.entries()) {
    result[k] = v;
  }
  return result;
}

function isValidRedirectUri(uri) {
  if (!uri || typeof uri !== 'string') return false;
  let parsed;
  try {
    parsed = new URL(uri);
  } catch {
    return false;
  }
  if (parsed.hash) return false;
  if (parsed.protocol === 'https:') return true;
  if (
    parsed.protocol === 'http:' &&
    (parsed.hostname === 'localhost' || parsed.hostname === '127.0.0.1' || parsed.hostname === '[::1]')
  ) {
    return true;
  }
  return false;
}

function matchRedirectUri(allowedList, target) {
  if (!isValidRedirectUri(target)) return false;
  if (!allowedList || allowedList.length === 0) return false;
  if (allowedList.includes(target)) return true;

  let targetUrl;
  try {
    targetUrl = new URL(target);
  } catch {
    return false;
  }
  const isLoopback =
    targetUrl.protocol === 'http:' &&
    (targetUrl.hostname === 'localhost' || targetUrl.hostname === '127.0.0.1' || targetUrl.hostname === '[::1]');
  if (!isLoopback) return false;

  for (const allowed of allowedList) {
    try {
      const allowedUrl = new URL(allowed);
      if (
        allowedUrl.protocol === targetUrl.protocol &&
        allowedUrl.hostname === targetUrl.hostname &&
        allowedUrl.pathname === targetUrl.pathname &&
        allowedUrl.search === targetUrl.search
      ) {
        return true;
      }
    } catch {
      // ignore invalid stored URL
    }
  }
  return false;
}

function isRedirectAllowedForClient(client, redirectUri) {
  if (!client || !isValidRedirectUri(redirectUri)) return false;
  return matchRedirectUri(client.redirect_uris, redirectUri);
}

function normalizeScope(requestedScope) {
  if (requestedScope === undefined || requestedScope === null || requestedScope === '') return DEFAULT_SCOPES.join(' ');
  if (!validScope(requestedScope)) throw new Error('Invalid scope');
  return Array.from(new Set(requestedScope.trim().split(/\s+/))).join(' ');
}

function safeEqual(a, b) {
  const bufA = Buffer.from(String(a || ''), 'utf8');
  const bufB = Buffer.from(String(b || ''), 'utf8');
  if (bufA.length !== bufB.length) return false;
  return crypto.timingSafeEqual(bufA, bufB);
}

function signAccessToken({ uid, email, clientId, scope, resource }) {
  const nowSec = Math.floor(Date.now() / 1000);
  if (!Number.isSafeInteger(uid) || uid <= 0 || typeof email !== 'string' || !email || !validScope(scope) || !ALLOWED_RESOURCES.has(resource) || !validClient(ownRecord(STATE.clients, clientId), clientId)) throw new Error('Invalid token grant');
  const header = {
    alg: 'RS256',
    typ: 'JWT',
    kid: KEYS.kid,
  };
  const payload = {
    iss: PUBLIC_ORIGIN,
    sub: String(uid),
    aud: resource,
    iat: nowSec,
    exp: nowSec + ACCESS_TOKEN_TTL_SEC,
    jti: crypto.randomUUID(),
    scope,
    client_id: clientId,
  };
  if (email) {
    payload.email = email;
  }
  const h = Buffer.from(JSON.stringify(header)).toString('base64url');
  const p = Buffer.from(JSON.stringify(payload)).toString('base64url');
  const sig = crypto.sign('RSA-SHA256', Buffer.from(`${h}.${p}`), KEYS.privateKeyPem).toString('base64url');
  return `${h}.${p}.${sig}`;
}

function requestUpstreamJson(method, reqPath, headers, bodyObj) {
  return new Promise((resolve, reject) => {
    const payload = bodyObj ? JSON.stringify(bodyObj) : null;
    const reqHeaders = {
      'Accept': 'application/json',
      ...headers,
    };
    if (payload !== null) {
      reqHeaders['Content-Type'] = 'application/json';
      reqHeaders['Content-Length'] = Buffer.byteLength(payload);
    }
    const req = http.request(
      {
        hostname: UPSTREAM_HOST,
        port: UPSTREAM_PORT,
        path: reqPath,
        method,
        headers: reqHeaders,
        timeout: 10000,
      },
      (res) => {
        const chunks = [];
        res.on('data', (c) => chunks.push(c));
        res.on('end', () => {
          const text = Buffer.concat(chunks).toString('utf8');
          try {
            resolve({ statusCode: res.statusCode, json: JSON.parse(text) });
          } catch {
            resolve({ statusCode: res.statusCode, json: null, text });
          }
        });
      }
    );
    req.on('timeout', () => req.destroy(new Error('Upstream login timeout')));
    req.on('error', reject);
    if (payload !== null) req.write(payload);
    req.end();
  });
}

async function verifyFnsCredentials(credentials, password) {
  const loginResp = await requestUpstreamJson(
    'POST',
    '/api/user/login',
    {
      'X-Client': 'WebGui',
      'User-Agent': 'fns-oauth-bridge/1.0',
    },
    { credentials, password }
  );

  const body = loginResp.json;
  if (
    loginResp.statusCode !== 200 ||
    !body ||
    !(body.status === true || body.code === 1) ||
    !body.data ||
    !body.data.token
  ) {
    return null;
  }

  // Revoke the temporary WebGui login token immediately so it does not linger in DB.
  try {
    await requestUpstreamJson(
      'POST',
      '/api/auth/logout',
      {
        'Authorization': `Bearer ${body.data.token}`,
        'X-Client': 'WebGui',
        'User-Agent': 'fns-oauth-bridge/1.0',
      },
      {}
    );
  } catch (err) {
    console.warn('Failed to revoke temporary WebGui token:', err.message);
  }

  if (!Number.isSafeInteger(Number(body.data.uid)) || Number(body.data.uid) <= 0 || !body.data.email || body.data.isDeleted) return null;
  return {
    uid: Number(body.data.uid),
    email: body.data.email || '',
    username: body.data.username || credentials,
  };
}

function renderAuthorizePage({ params, client, errorMsg }) {
  const scopeList = normalizeScope(params.scope).split(' ');
  let redirectHost = params.redirect_uri;
  try {
    redirectHost = new URL(params.redirect_uri).origin;
  } catch {
    // keep raw string if parse failed
  }

  const hiddenFields = [
    ['client_id', params.client_id],
    ['redirect_uri', params.redirect_uri],
    ['response_type', params.response_type || 'code'],
    ['scope', params.scope || ''],
    ['state', params.state || ''],
    ['code_challenge', params.code_challenge || ''],
    ['code_challenge_method', params.code_challenge_method || ''],
    ['resource', params.resource || RESOURCE_URI],
    ['nonce', params.nonce || ''],
  ]
    .map(([k, v]) => `<input type="hidden" name="${escapeHtml(k)}" value="${escapeHtml(v)}">`)
    .join('\n      ');

  const errorBlock = errorMsg
    ? `<div class="error">${escapeHtml(errorMsg)}</div>`
    : '';

  return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Fast Note Sync - OAuth 授权</title>
  <link rel="icon" type="image/svg+xml" href="/favicon.svg">
  <link rel="icon" type="image/png" sizes="192x192" href="/favicon.png">
  <link rel="shortcut icon" href="/favicon.ico">
  <link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">
  <style>
    :root { color-scheme: light dark; }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
      background: #0f172a;
      color: #e2e8f0;
    }
    .card {
      width: 100%;
      max-width: 440px;
      background: #1e293b;
      border: 1px solid #334155;
      border-radius: 14px;
      padding: 28px;
      box-shadow: 0 20px 50px rgba(0, 0, 0, 0.35);
    }
    h1 { margin: 0 0 6px; font-size: 20px; color: #f8fafc; }
    .sub { margin: 0 0 20px; font-size: 13px; color: #94a3b8; line-height: 1.5; }
    .meta {
      background: #0f172a;
      border: 1px solid #334155;
      border-radius: 10px;
      padding: 12px 14px;
      margin-bottom: 18px;
      font-size: 13px;
    }
    .meta div { margin: 4px 0; word-break: break-all; }
    .label { color: #94a3b8; }
    .scopes { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 8px; }
    .scope-tag {
      background: #1d4ed8;
      color: #eff6ff;
      padding: 2px 8px;
      border-radius: 999px;
      font-size: 12px;
      font-family: monospace;
    }
    .error {
      background: rgba(239, 68, 68, 0.15);
      border: 1px solid #ef4444;
      color: #fecaca;
      padding: 10px 12px;
      border-radius: 8px;
      margin-bottom: 16px;
      font-size: 13px;
    }
    label.field { display: block; margin-bottom: 14px; font-size: 13px; color: #cbd5e1; }
    input[type="text"], input[type="password"] {
      width: 100%;
      margin-top: 6px;
      padding: 10px 12px;
      border-radius: 8px;
      border: 1px solid #475569;
      background: #0f172a;
      color: #f8fafc;
      font-size: 14px;
    }
    .actions { display: flex; gap: 10px; margin-top: 20px; }
    button {
      flex: 1;
      padding: 11px 14px;
      border: 0;
      border-radius: 8px;
      font-size: 14px;
      font-weight: 600;
      cursor: pointer;
    }
    .btn-primary { background: #2563eb; color: #fff; }
    .btn-primary:hover { background: #1d4ed8; }
    .btn-secondary { background: #334155; color: #e2e8f0; flex: 0.5; }
    .btn-secondary:hover { background: #475569; }
  </style>
</head>
<body>
  <div class="card">
    <h1>授权访问 Fast Note Sync</h1>
    <p class="sub">请使用你的 FNS 账号密码登录，确认授权外部 MCP 客户端访问你的笔记库。</p>
    <div class="meta">
      <div><span class="label">客户端：</span><strong>${escapeHtml(client.client_name || client.client_id)}</strong></div>
      <div><span class="label">资源：</span><code>${escapeHtml(params.resource || RESOURCE_URI)}</code></div>
      <div><span class="label">回调域：</span><code>${escapeHtml(redirectHost)}</code></div>
      <div><span class="label">权限范围：</span>
        <div class="scopes">${scopeList.map((s) => `<span class="scope-tag">${escapeHtml(s)}</span>`).join('')}</div>
      </div>
    </div>
    ${errorBlock}
    <form method="POST" action="/oauth/authorize">
      ${hiddenFields}
      <label class="field">
        用户名或邮箱
        <input type="text" name="credentials" autocomplete="username" required autofocus>
      </label>
      <label class="field">
        FNS 登录密码
        <input type="password" name="password" autocomplete="current-password" required>
      </label>
      <div class="actions">
        <button type="submit" name="action" value="deny" class="btn-secondary" formnovalidate>拒绝</button>
        <button type="submit" name="action" value="approve" class="btn-primary">登录并授权</button>
      </div>
    </form>
  </div>
</body>
</html>`;
}

function renderErrorPage(title, message) {
  return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>${escapeHtml(title)}</title>
  <style>
    body { font-family: sans-serif; background: #0f172a; color: #e2e8f0; display: flex; justify-content: center; align-items: center; min-height: 100vh; margin: 0; padding: 20px; }
    .box { max-width: 480px; background: #1e293b; border: 1px solid #334155; border-radius: 12px; padding: 24px; }
    h1 { margin-top: 0; font-size: 18px; color: #f87171; }
    p { font-size: 14px; line-height: 1.6; color: #cbd5e1; word-break: break-word; }
  </style>
</head>
<body>
  <div class="box">
    <h1>${escapeHtml(title)}</h1>
    <p>${escapeHtml(message)}</p>
  </div>
</body>
</html>`;
}

function handleAuthorizationServerMetadata(res, headOnly = false) {
  sendJson(res, 200, {
    issuer: PUBLIC_ORIGIN,
    authorization_endpoint: `${PUBLIC_ORIGIN}/oauth/authorize`,
    token_endpoint: `${PUBLIC_ORIGIN}/oauth/token`,
    device_authorization_endpoint: `${PUBLIC_ORIGIN}/oauth/device/code`,
    registration_endpoint: `${PUBLIC_ORIGIN}/oauth/register`,
    jwks_uri: `${PUBLIC_ORIGIN}/.well-known/jwks.json`,
    scopes_supported: DEFAULT_SCOPES,
    response_types_supported: ['code'],
    response_modes_supported: ['query'],
    grant_types_supported: ['authorization_code', 'refresh_token', DEVICE_GRANT],
    token_endpoint_auth_methods_supported: ['none', 'client_secret_post', 'client_secret_basic'],
    code_challenge_methods_supported: ['S256'],
    authorization_response_iss_parameter_supported: true,
    service_documentation: PUBLIC_ORIGIN,
  }, {}, headOnly);
}

function handleJwks(res, headOnly = false) {
  sendJson(res, 200, { keys: [KEYS.jwk] }, { 'Cache-Control': 'public, max-age=300' }, headOnly);
}

async function handleRegister(req, res) {
  let body;
  try {
    const raw = await readBody(req);
    body = raw ? JSON.parse(raw) : {};
  } catch {
    return sendJson(res, 400, { error: 'invalid_client_metadata', error_description: 'Invalid JSON body' });
  }

  if (!body || typeof body !== 'object' || Array.isArray(body) || Object.keys(STATE.clients).length >= MAX_CLIENTS) return sendJson(res, 400, { error: 'invalid_client_metadata' });
  if (body.scope !== undefined && !validScope(body.scope)) return sendJson(res, 400, { error: 'invalid_scope' });
  const redirectUris = Array.isArray(body.redirect_uris) ? body.redirect_uris : [];
  const grants = body.grant_types === undefined ? ['authorization_code', 'refresh_token'] : body.grant_types;
  if (!Array.isArray(grants) || !grants.length || grants.some(g => !['authorization_code', 'refresh_token', DEVICE_GRANT].includes(g)) || (!grants.includes('authorization_code') && !grants.includes(DEVICE_GRANT))) return sendJson(res, 400, { error: 'invalid_client_metadata' });
  if ((grants.includes('authorization_code') && redirectUris.length === 0) || redirectUris.length > 10 || !redirectUris.every(isValidRedirectUri)) {
    return sendJson(res, 400, {
      error: 'invalid_redirect_uri',
      error_description: 'redirect_uris must be a non-empty array of valid https or loopback http URLs',
    });
  }

  const authMethod = body.token_endpoint_auth_method || 'client_secret_basic';
  if (!['none', 'client_secret_post', 'client_secret_basic'].includes(authMethod)) {
    return sendJson(res, 400, {
      error: 'invalid_client_metadata',
      error_description: 'Unsupported token_endpoint_auth_method',
    });
  }

  const clientId = `dcr_${crypto.randomBytes(16).toString('hex')}`;
  const clientSecret = authMethod === 'none' ? undefined : crypto.randomBytes(32).toString('base64url');
  const nowSec = Math.floor(Date.now() / 1000);

  const clientRecord = {
    client_id: clientId,
    ...(clientSecret ? { client_secret: clientSecret } : {}),
    client_name: typeof body.client_name === 'string' && body.client_name.trim() ? body.client_name.trim() : 'MCP Client',
    redirect_uris: redirectUris,
    grant_types: Array.isArray(body.grant_types) && body.grant_types.length > 0 ? body.grant_types : ['authorization_code', 'refresh_token'],
    response_types: Array.isArray(body.response_types) && body.response_types.length > 0 ? body.response_types : ['code'],
    token_endpoint_auth_method: authMethod,
    scope: typeof body.scope === 'string' ? body.scope : DEFAULT_SCOPES.join(' '),
    client_id_issued_at: nowSec,
    ...(clientSecret ? { client_secret_expires_at: 0 } : {}),
    created_at: nowSec,
  };

  STATE.clients[clientId] = clientRecord;
  saveState();

  return sendJson(res, 201, {
    client_id: clientRecord.client_id,
    ...(clientRecord.client_secret ? { client_secret: clientRecord.client_secret } : {}),
    client_name: clientRecord.client_name,
    redirect_uris: clientRecord.redirect_uris,
    grant_types: clientRecord.grant_types,
    response_types: clientRecord.response_types,
    token_endpoint_auth_method: clientRecord.token_endpoint_auth_method,
    scope: clientRecord.scope,
    client_id_issued_at: clientRecord.client_id_issued_at,
    ...(clientRecord.client_secret ? { client_secret_expires_at: 0 } : {}),
  });
}

function validateAuthorizeParams(params) {
  const clientId = String(params.client_id || '').trim();
  const redirectUri = String(params.redirect_uri || '').trim();
  const responseType = String(params.response_type || '').trim();
  const challengeMethod = params.code_challenge_method;

  const client = ownRecord(STATE.clients, clientId);
  if (!validClient(client, clientId)) {
    return { error: '未知的 client_id，请检查客户端配置或重新注册。' };
  }
  if (!client.grant_types.includes('authorization_code')) return { error: 'Client is not authorized for authorization code' };
  if (!isRedirectAllowedForClient(client, redirectUri)) {
    return { error: 'redirect_uri 未被注册或协议不合法（仅允许 https 或 localhost）。' };
  }
  if (responseType !== 'code') {
    return { error: '不支持的 response_type，仅支持 authorization code 模式。', redirectUri, client };
  }
  const resource = params.resource || RESOURCE_URI;
  if (!ALLOWED_RESOURCES.has(resource)) return { error: 'Invalid resource' };
  if (params.scope && !validScope(params.scope)) return { error: 'Invalid scope' };
  const requested = normalizeScope(params.scope).split(' ');
  if (requested.some(scope => !client.scope.split(/\s+/).includes(scope))) return { error: 'Scope exceeds client registration' };
  if (challengeMethod !== 'S256' || typeof params.code_challenge !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(params.code_challenge)) {
    return { error: 'PKCE S256 is required' };
  }
  return { client };
}

async function handleAuthorizeGet(reqUrl, res) {
  const params = {
    client_id: reqUrl.searchParams.get('client_id') || '',
    redirect_uri: reqUrl.searchParams.get('redirect_uri') || '',
    response_type: reqUrl.searchParams.get('response_type') || '',
    scope: reqUrl.searchParams.get('scope') || '',
    state: reqUrl.searchParams.get('state') || '',
    code_challenge: reqUrl.searchParams.get('code_challenge') || '',
    code_challenge_method: reqUrl.searchParams.get('code_challenge_method') || '',
    resource: reqUrl.searchParams.get('resource') || '',
    nonce: reqUrl.searchParams.get('nonce') || '',
  };

  const check = validateAuthorizeParams(params);
  if (check.error) {
    return sendHtml(res, 400, renderErrorPage('OAuth 授权参数无效', check.error));
  }

  return sendHtml(res, 200, renderAuthorizePage({ params, client: check.client, errorMsg: '' }));
}

async function handleAuthorizePost(req, res) {
  let params;
  try {
    const raw = await readBody(req);
    params = parseFormOrJson(req, raw);
  } catch {
    return sendHtml(res, 400, renderErrorPage('请求异常', '无法解析表单请求体。'));
  }

  const check = validateAuthorizeParams(params);
  if (check.error) {
    return sendHtml(res, 400, renderErrorPage('OAuth 授权参数无效', check.error));
  }

  const redirectTarget = new URL(params.redirect_uri);
  if (params.action === 'deny') {
    redirectTarget.searchParams.set('error', 'access_denied');
    redirectTarget.searchParams.set('iss', PUBLIC_ORIGIN);
    if (params.state) redirectTarget.searchParams.set('state', params.state);
    res.writeHead(302, { Location: redirectTarget.toString(), 'Cache-Control': 'no-store' });
    return res.end();
  }

  const credentials = String(params.credentials || '').trim();
  const password = String(params.password || '');
  if (!credentials || !password) {
    return sendHtml(
      res,
      400,
      renderAuthorizePage({ params, client: check.client, errorMsg: '请输入用户名/邮箱和密码。' })
    );
  }

  let user;
  try {
    user = await verifyFnsCredentials(credentials, password);
  } catch (err) {
    console.error('FNS credential verification error:', err.message);
    return sendHtml(
      res,
      502,
      renderAuthorizePage({ params, client: check.client, errorMsg: '连接 FNS 验证服务失败，请稍后重试。' })
    );
  }

  if (!user) {
    return sendHtml(
      res,
      401,
      renderAuthorizePage({ params, client: check.client, errorMsg: 'FNS 用户名或密码错误。' })
    );
  }

  pruneAuthCodes();
  const code = crypto.randomBytes(32).toString('base64url');
  authCodes.set(code, {
    client_id: check.client.client_id,
    redirect_uri: params.redirect_uri,
    code_challenge: params.code_challenge,
    code_challenge_method: 'S256',
    scope: normalizeScope(params.scope),
    resource: params.resource || RESOURCE_URI,
    uid: user.uid,
    email: user.email,
    expiresAt: Date.now() + AUTH_CODE_TTL_MS,
  });

  redirectTarget.searchParams.set('code', code);
  redirectTarget.searchParams.set('iss', PUBLIC_ORIGIN);
  if (params.state) {
    redirectTarget.searchParams.set('state', params.state);
  }
  res.writeHead(302, {
    Location: redirectTarget.toString(),
    'Cache-Control': 'no-store',
  });
  return res.end();
}

function extractClientCredentials(req, body) {
  let clientId = body.client_id ? String(body.client_id) : '';
  let clientSecret = body.client_secret ? String(body.client_secret) : '';

  const authHeader = String(req.headers.authorization || '');
  if (authHeader.startsWith('Basic ')) {
    try {
      const decoded = Buffer.from(authHeader.slice(6).trim(), 'base64').toString('utf8');
      const idx = decoded.indexOf(':');
      if (idx !== -1) {
        const basicId = decodeURIComponent(decoded.slice(0, idx));
        const basicSecret = decodeURIComponent(decoded.slice(idx + 1));
        if (!clientId) clientId = basicId;
        if (!clientSecret) clientSecret = basicSecret;
      }
    } catch {
      // ignore malformed Basic header
    }
  }
  return { clientId, clientSecret };
}

function pruneDevices() {
  const now = Date.now();
  for (const [key, entry] of deviceCodes) if (entry.expiresAt + DEVICE_TTL_MS <= now) deviceCodes.delete(key);
  for (const [key, session] of deviceSessions) if (session.expiresAt <= now) deviceSessions.delete(key);
  for (const [key, attempt] of deviceAttempts) if (attempt.until <= now) deviceAttempts.delete(key);
}

function deviceRateAllowed(req) {
  pruneDevices();
  // Use the socket address, not a client-controlled forwarded header.
  const ip = req.socket.remoteAddress || 'unknown';
  let attempt = deviceAttempts.get(ip);
  if (!attempt) {
    if (deviceAttempts.size >= 10000) return false;
    attempt = { count: 0, until: Date.now() + 60 * 1000 };
    deviceAttempts.set(ip, attempt);
  }
  return ++attempt.count <= 20;
}

async function handleDeviceCode(req, res) {
  const headers = { 'Cache-Control': 'no-store', Pragma: 'no-cache' };
  let body;
  try { body = parseFormOrJson(req, await readBody(req, 16384)); } catch { return sendJson(res, 400, { error: 'invalid_request' }, headers); }
  const client = ownRecord(STATE.clients, body.client_id);
  if (!validClient(client, body.client_id) || client.token_endpoint_auth_method !== 'none' || !client.grant_types.includes(DEVICE_GRANT)) return sendJson(res, 400, { error: 'invalid_client' }, headers);
  if (!ALLOWED_RESOURCES.has(body.resource)) return sendJson(res, 400, { error: 'invalid_target' }, headers);
  if (!validScope(body.scope)) return sendJson(res, 400, { error: 'invalid_scope' }, headers);
  const scope = normalizeScope(body.scope);
  if (scope.split(' ').some(s => !client.scope.split(/\s+/).includes(s))) return sendJson(res, 400, { error: 'invalid_scope' }, headers);
  pruneDevices();
  if (deviceCodes.size >= 10000) return sendJson(res, 503, { error: 'temporarily_unavailable' }, headers);
  let userCode;
  const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';
  do {
    const bytes = crypto.randomBytes(8);
    userCode = Array.from(bytes, b => alphabet[b & 31]).join('').replace(/^(.{4})/, '$1-');
  } while (Array.from(deviceCodes.values()).some(e => e.userCode === userCode));
  const deviceCode = crypto.randomBytes(32).toString('base64url');
  deviceCodes.set(deviceCode, { userCode, client_id: client.client_id, resource: body.resource, scope, status: 'pending', expiresAt: Date.now() + DEVICE_TTL_MS, interval: DEVICE_INTERVAL_SEC, lastPoll: 0 });
  const verificationUri = `${PUBLIC_ORIGIN}/oauth/device`;
  return sendJson(res, 200, { device_code: deviceCode, user_code: userCode, verification_uri: verificationUri, verification_uri_complete: `${verificationUri}?user_code=${encodeURIComponent(userCode)}`, expires_in: DEVICE_TTL_MS / 1000, interval: DEVICE_INTERVAL_SEC }, headers);
}

function deviceHtml(content) {
  return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>设备授权</title></head><body><main><h1>Fast Note Sync 设备授权</h1>${content}</main></body></html>`;
}

function deviceCookie(req) {
  const match = String(req.headers.cookie || '').match(/(?:^|;\s*)fns_device=([A-Za-z0-9_-]+)/);
  return match && match[1];
}

function deviceForm(entry, session, error = '') {
  const client = ownRecord(STATE.clients, entry.client_id);
  return deviceHtml(`<p>${escapeHtml(error)}</p><p>请确认浏览器显示的短码与设备上的短码一致。</p><p>短码：<strong>${escapeHtml(entry.userCode)}</strong></p><p>客户端：${escapeHtml(client.client_name || client.client_id)}</p><p>资源：<code>${escapeHtml(entry.resource)}</code></p><p>权限：<code>${escapeHtml(entry.scope)}</code></p><form method="post" action="/oauth/device"><input type="hidden" name="csrf" value="${escapeHtml(session.csrf)}"><label>用户名或邮箱 <input name="credentials" autocomplete="username" required></label><label>密码 <input type="password" name="password" autocomplete="current-password" required></label><button name="action" value="approve">登录并授权</button><button name="action" value="deny" formnovalidate>拒绝</button></form>`);
}

function handleDeviceGet(req, reqUrl, res) {
  if (!deviceRateAllowed(req)) return sendHtml(res, 429, deviceHtml('<p>请求过于频繁，请稍后重试。</p>'));
  const code = (reqUrl.searchParams.get('user_code') || '').trim().toUpperCase();
  if (!code) return sendHtml(res, 200, deviceHtml('<form method="get" action="/oauth/device"><label>设备短码 <input name="user_code" required></label><button>继续</button></form>'));
  const found = Array.from(deviceCodes.entries()).find(([, e]) => e.userCode === code && e.status === 'pending' && e.expiresAt > Date.now());
  if (!found) return sendHtml(res, 400, deviceHtml('<p>短码无效或已过期。</p>'));
  if (deviceSessions.size >= 10000) return sendHtml(res, 503, deviceHtml('<p>请稍后重试。</p>'));
  const id = crypto.randomBytes(32).toString('base64url');
  const session = { csrf: crypto.randomBytes(32).toString('base64url'), deviceCode: found[0], expiresAt: found[1].expiresAt };
  deviceSessions.set(id, session);
  res.setHeader('Set-Cookie', `fns_device=${id}; Path=/oauth/device; HttpOnly; SameSite=Strict${PUBLIC_ORIGIN.startsWith('https:') ? '; Secure' : ''}`);
  res.setHeader('Referrer-Policy', 'no-referrer');
  return sendHtml(res, 200, deviceForm(found[1], session));
}

async function handleDevicePost(req, res) {
  if (!deviceRateAllowed(req)) return sendHtml(res, 429, deviceHtml('<p>请求过于频繁，请稍后重试。</p>'));
  let body;
  try { body = parseFormOrJson(req, await readBody(req, 16384)); } catch { return sendHtml(res, 400, deviceHtml('<p>请求无效。</p>')); }
  const id = deviceCookie(req);
  const session = deviceSessions.get(id);
  const entry = session && deviceCodes.get(session.deviceCode);
  if (!session || !safeEqual(body.csrf, session.csrf) || !entry || entry.status !== 'pending' || entry.expiresAt <= Date.now()) return sendHtml(res, 400, deviceHtml('<p>会话无效或已过期。</p>'));
  if (body.action === 'deny') {
    entry.status = 'denied'; deviceSessions.delete(id);
    return sendHtml(res, 200, deviceHtml('<p>已拒绝授权。</p>'));
  }
  if (body.action !== 'approve' || !body.credentials || !body.password) return sendHtml(res, 400, deviceForm(entry, session, '请输入账号和密码。'));
  let user;
  try { user = await verifyFnsCredentials(String(body.credentials).trim(), String(body.password)); } catch { return sendHtml(res, 502, deviceForm(entry, session, '验证服务不可用。')); }
  if (!user) return sendHtml(res, 401, deviceForm(entry, session, '用户名或密码错误。'));
  if (entry.status !== 'pending' || entry.expiresAt <= Date.now()) return sendHtml(res, 400, deviceHtml('<p>授权已结束或过期。</p>'));
  entry.uid = user.uid; entry.email = user.email; entry.status = 'approved'; deviceSessions.delete(id);
  return sendHtml(res, 200, deviceHtml('<p>授权成功，可以返回设备。</p>'));
}

function issueGrant(res, client, entry, headers) {
  const accessToken = signAccessToken({ uid: entry.uid, email: entry.email, clientId: client.client_id, scope: entry.scope, resource: entry.resource });
  const refreshToken = crypto.randomBytes(48).toString('base64url');
  if (client.grant_types.includes('refresh_token')) STATE.refreshTokens[refreshToken] = { client_id: client.client_id, uid: entry.uid, email: entry.email, scope: entry.scope, resource: entry.resource, expiresAt: Math.floor(Date.now() / 1000) + REFRESH_TOKEN_TTL_SEC, sessionExpiresAt: Math.floor(Date.now() / 1000) + MAX_SESSION_SEC };
  saveState();
  return sendJson(res, 200, { access_token: accessToken, token_type: 'Bearer', expires_in: ACCESS_TOKEN_TTL_SEC, ...(client.grant_types.includes('refresh_token') ? { refresh_token: refreshToken } : {}), scope: entry.scope }, headers);
}

async function handleToken(req, res) {
  const noStore = { 'Cache-Control': 'no-store', 'Pragma': 'no-cache' };
  let body;
  try {
    const raw = await readBody(req);
    body = parseFormOrJson(req, raw);
  } catch {
    return sendJson(res, 400, { error: 'invalid_request', error_description: 'Malformed request body' }, noStore);
  }

  const { clientId, clientSecret } = extractClientCredentials(req, body);
  const client = ownRecord(STATE.clients, clientId);
  if (!validClient(client, clientId)) {
    return sendJson(res, 401, { error: 'invalid_client', error_description: 'Unknown client_id' }, noStore);
  }

  const usesBasic = String(req.headers.authorization || '').startsWith('Basic ');
  if ((client.token_endpoint_auth_method === 'client_secret_basic' && !usesBasic) || (client.token_endpoint_auth_method === 'client_secret_post' && usesBasic) || (client.token_endpoint_auth_method === 'none' && (usesBasic || clientSecret))) return sendJson(res, 401, { error: 'invalid_client' }, noStore);
  if (client.token_endpoint_auth_method !== 'none') {
    if (!clientSecret || !safeEqual(clientSecret, client.client_secret)) {
      return sendJson(res, 401, { error: 'invalid_client', error_description: 'Invalid client_secret' }, noStore);
    }
  }

  const grantType = String(body.grant_type || '');
  if (!client.grant_types.includes(grantType)) return sendJson(res, 400, { error: 'unauthorized_client' }, noStore);
  if (grantType === DEVICE_GRANT) {
    const code = String(body.device_code || '');
    const entry = deviceCodes.get(code);
    if (!entry || entry.client_id !== client.client_id) return sendJson(res, 400, { error: 'invalid_grant' }, noStore);
    if (entry.expiresAt <= Date.now()) return sendJson(res, 400, { error: 'expired_token' }, noStore);
    if ((body.resource && body.resource !== entry.resource) || (body.scope && body.scope !== entry.scope)) return sendJson(res, 400, { error: 'invalid_target' }, noStore);
    const now = Date.now();
    if (entry.lastPoll && now - entry.lastPoll < entry.interval * 1000) { entry.interval += 5; entry.lastPoll = now; return sendJson(res, 400, { error: 'slow_down' }, noStore); }
    entry.lastPoll = now;
    if (entry.status === 'pending') return sendJson(res, 400, { error: 'authorization_pending' }, noStore);
    if (entry.status === 'denied') { deviceCodes.delete(code); return sendJson(res, 400, { error: 'access_denied' }, noStore); }
    deviceCodes.delete(code);
    return issueGrant(res, client, entry, noStore);
  }
  if (grantType === 'authorization_code') {
    pruneAuthCodes();
    const code = String(body.code || '');
    const entry = authCodes.get(code);
    authCodes.delete(code);

    if (!entry || entry.expiresAt <= Date.now()) {
      return sendJson(res, 400, { error: 'invalid_grant', error_description: 'Invalid or expired authorization code' }, noStore);
    }
    if (entry.client_id !== client.client_id) {
      return sendJson(res, 400, { error: 'invalid_grant', error_description: 'client_id mismatch' }, noStore);
    }
    if (String(body.redirect_uri || '') !== entry.redirect_uri) {
      return sendJson(res, 400, { error: 'invalid_grant', error_description: 'redirect_uri mismatch' }, noStore);
    }

    const verifier = body.code_verifier;
    if (entry.code_challenge_method !== 'S256' || typeof entry.code_challenge !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(entry.code_challenge) || typeof verifier !== 'string' || !/^[A-Za-z0-9._~-]{43,128}$/.test(verifier)) {
      return sendJson(res, 400, { error: 'invalid_grant' }, noStore);
    }
    const computed = crypto.createHash('sha256').update(verifier).digest('base64url');
    if (!safeEqual(computed, entry.code_challenge)) return sendJson(res, 400, { error: 'invalid_grant' }, noStore);

    if (!ALLOWED_RESOURCES.has(entry.resource) || (body.resource && body.resource !== entry.resource) || !validScope(entry.scope) || !Number.isSafeInteger(entry.uid) || entry.uid <= 0) return sendJson(res, 400, { error: 'invalid_grant' }, noStore);
    return issueGrant(res, client, entry, noStore);
  }

  if (grantType === 'refresh_token') {
    const oldRefresh = String(body.refresh_token || '');
    const stored = ownRecord(STATE.refreshTokens, oldRefresh);
    if (!validGrant(stored)) {
      if (stored) {
        delete STATE.refreshTokens[oldRefresh];
        saveState();
      }
      return sendJson(res, 400, { error: 'invalid_grant', error_description: 'Invalid or expired refresh_token' }, noStore);
    }
    if (stored.client_id !== client.client_id) {
      return sendJson(res, 400, { error: 'invalid_grant', error_description: 'client_id mismatch' }, noStore);
    }

    if ((body.resource && body.resource !== stored.resource) || (body.scope && body.scope !== stored.scope)) return sendJson(res, 400, { error: 'invalid_target' }, noStore);
    delete STATE.refreshTokens[oldRefresh];
    const newRefresh = crypto.randomBytes(48).toString('base64url');
    STATE.refreshTokens[newRefresh] = {
      ...stored,
      expiresAt: Math.min(stored.sessionExpiresAt, Math.floor(Date.now() / 1000) + REFRESH_TOKEN_TTL_SEC),
    };
    saveState();

    const accessToken = signAccessToken({
      uid: stored.uid,
      email: stored.email,
      clientId: client.client_id,
      scope: stored.scope,
      resource: stored.resource,
    });

    return sendJson(
      res,
      200,
      {
        access_token: accessToken,
        token_type: 'Bearer',
        expires_in: ACCESS_TOKEN_TTL_SEC,
        refresh_token: newRefresh,
        scope: stored.scope,
      },
      noStore
    );
  }

  return sendJson(res, 400, { error: 'unsupported_grant_type', error_description: 'Supported: authorization_code, refresh_token' }, noStore);
}

function proxyHttp(req, res) {
  req.setTimeout(0);
  res.setTimeout(0);
  if (req.socket) {
    req.socket.setNoDelay(true);
    req.socket.setTimeout(0);
  }

  const headers = { ...req.headers };
  if (!headers['x-forwarded-for'] && req.socket && req.socket.remoteAddress) {
    headers['x-forwarded-for'] = req.socket.remoteAddress;
  }

  const proxyReq = http.request(
    {
      hostname: UPSTREAM_HOST,
      port: UPSTREAM_PORT,
      path: req.url,
      method: req.method,
      headers,
      timeout: 0,
    },
    (proxyRes) => {
      proxyRes.setTimeout(0);
      res.writeHead(proxyRes.statusCode || 502, proxyRes.headers);
      proxyRes.pipe(res);
    }
  );

  proxyReq.on('error', (err) => {
    console.error('Upstream proxy error:', req.method, req.url, err.message);
    if (!res.headersSent) {
      res.writeHead(502, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify({ error: 'bad_gateway', message: 'Upstream FNS service unavailable' }));
    } else {
      res.destroy(err);
    }
  });

  req.on('aborted', () => proxyReq.destroy());
  req.pipe(proxyReq);
}

function handleUpgrade(req, clientSocket, head) {
  clientSocket.setNoDelay(true);
  clientSocket.setTimeout(0);

  const upstreamSocket = net.connect(UPSTREAM_PORT, UPSTREAM_HOST, () => {
    let rawReq = `${req.method} ${req.url} HTTP/${req.httpVersion}\r\n`;
    for (let i = 0; i < req.rawHeaders.length; i += 2) {
      rawReq += `${req.rawHeaders[i]}: ${req.rawHeaders[i + 1]}\r\n`;
    }
    rawReq += '\r\n';
    upstreamSocket.write(rawReq);
    if (head && head.length > 0) {
      upstreamSocket.write(head);
    }
    upstreamSocket.pipe(clientSocket);
    clientSocket.pipe(upstreamSocket);
  });

  upstreamSocket.setNoDelay(true);
  upstreamSocket.setTimeout(0);

  const cleanup = () => {
    if (!clientSocket.destroyed) clientSocket.destroy();
    if (!upstreamSocket.destroyed) upstreamSocket.destroy();
  };
  upstreamSocket.on('error', cleanup);
  clientSocket.on('error', cleanup);
  upstreamSocket.on('close', cleanup);
  clientSocket.on('close', cleanup);
}

async function handleProtectedResourceMetadata(req, res) {
  try {
    const resp = await requestUpstreamJson('GET', req.url, { 'Accept': 'application/json' }, null);
    if (resp.statusCode === 200 && resp.json && typeof resp.json === 'object') {
      const meta = { ...resp.json };
      meta.jwks_uri = `${PUBLIC_ORIGIN}/.well-known/jwks.json`;
      if (!Array.isArray(meta.scopes_supported) || meta.scopes_supported.length === 0) {
        meta.scopes_supported = DEFAULT_SCOPES;
      }
      return sendJson(res, 200, meta, { 'Cache-Control': 'no-store' }, req.method === 'HEAD');
    }
  } catch (err) {
    console.warn('Protected resource metadata upstream fallback:', err.message);
  }
  return proxyHttp(req, res);
}

function sendStaticIcon(res, asset, headOnly = false) {
  setCorsHeaders(res);
  res.writeHead(200, {
    'Content-Type': asset.contentType,
    'Content-Length': asset.body.length,
    'Cache-Control': 'public, max-age=86400',
  });
  res.end(headOnly ? undefined : asset.body);
}

const server = http.createServer(async (req, res) => {
  try {
    const reqUrl = new URL(req.url, 'http://localhost');
    const pathname = reqUrl.pathname;

    if ((req.method === 'GET' || req.method === 'HEAD') && STATIC_ICONS.has(pathname)) {
      return sendStaticIcon(res, STATIC_ICONS.get(pathname), req.method === 'HEAD');
    }

    if (
      req.method === 'OPTIONS' &&
      (pathname.startsWith('/.well-known/') || pathname.startsWith('/oauth/'))
    ) {
      setCorsHeaders(res);
      res.writeHead(204);
      return res.end();
    }

    if (
      (req.method === 'GET' || req.method === 'HEAD') &&
      (pathname === '/.well-known/oauth-protected-resource' ||
        pathname.startsWith('/.well-known/oauth-protected-resource/'))
    ) {
      return await handleProtectedResourceMetadata(req, res);
    }

    if (
      (req.method === 'GET' || req.method === 'HEAD') &&
      (pathname === '/.well-known/oauth-authorization-server' ||
        pathname.startsWith('/.well-known/oauth-authorization-server/') ||
        pathname === '/.well-known/openid-configuration' ||
        pathname.startsWith('/.well-known/openid-configuration/') ||
        pathname.endsWith('/.well-known/openid-configuration'))
    ) {
      return handleAuthorizationServerMetadata(res, req.method === 'HEAD');
    }

    if ((req.method === 'GET' || req.method === 'HEAD') && pathname === '/.well-known/jwks.json') {
      return handleJwks(res, req.method === 'HEAD');
    }

    if (req.method === 'POST' && pathname === '/oauth/register') {
      return await handleRegister(req, res);
    }

    if (req.method === 'POST' && pathname === '/oauth/device/code') return await handleDeviceCode(req, res);
    if (pathname === '/oauth/device' && req.method === 'GET') return handleDeviceGet(req, reqUrl, res);
    if (pathname === '/oauth/device' && req.method === 'POST') return await handleDevicePost(req, res);

    if (pathname === '/oauth/authorize') {
      if (req.method === 'GET') {
        return await handleAuthorizeGet(reqUrl, res);
      }
      if (req.method === 'POST') {
        return await handleAuthorizePost(req, res);
      }
    }

    if (req.method === 'POST' && pathname === '/oauth/token') {
      return await handleToken(req, res);
    }

    return proxyHttp(req, res);
  } catch (err) {
    console.error('Unhandled request error:', err);
    if (!res.headersSent) {
      sendJson(res, 500, { error: 'server_error', error_description: 'Internal server error' });
    }
  }
});

server.requestTimeout = 0;
server.headersTimeout = 60000;
server.keepAliveTimeout = 65000;
server.on('upgrade', handleUpgrade);

server.listen(LISTEN_PORT, '0.0.0.0', () => {
  console.log(
    JSON.stringify({
      msg: 'fns-oauth sidecar listening',
      port: LISTEN_PORT,
      upstream: `${UPSTREAM_HOST}:${UPSTREAM_PORT}`,
      publicOrigin: PUBLIC_ORIGIN,
      resourceUri: RESOURCE_URI,
      defaultClientId: DEFAULT_CLIENT_ID,
    })
  );
});
