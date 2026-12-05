# Using sessions from the web and Tauri clients

This is the client-side contract for the session API (`POST /v1/auth/login|register|refresh|logout`,
`GET|DELETE /v1/auth/sessions`). The server side is described in the README ("Sessions and tokens") and in
[openapi.yaml](../openapi.yaml). Everything here assumes the Delta app client: one SvelteKit 5 codebase
(adapter-static SPA, `ssr` off) that ships both as a hosted web build and inside Tauri 2.

## 1. What to build, in one table

| Client | `session` mode | Refresh token lives in | Access token lives in |
| --- | --- | --- | --- |
| Tauri app, any server | `token` | OS keychain, **handled in Rust** | memory |
| Web build served from the **same site** as the API | `cookie` | `HttpOnly` cookie (JS never sees it) | memory |
| Web build talking to a **different site** (login-server picker, self-hosted servers) | `token` | memory only (lost on reload, see 3.3) | memory |
| Web build behind your own backend-for-frontend (optional) | `token`, used by the backend | the backend | the backend or memory |

Never use `localStorage`, `sessionStorage`, IndexedDB or a URL for either token. The point of the change is that a
script injected into the page (an XSS bug) can no longer carry a one-year credential away.

## 2. How the tokens behave

- **Access token**: a JWT, `expiresIn` seconds (600 by default). Send it as `Authorization: Bearer ...` and to the WebSocket.
  The server does not check it against the session on every request, so after a revocation it still works until it
  expires. Do not cache its claims for anything security relevant.
- **Refresh token**: opaque, single use. Every `POST /auth/refresh` returns a new one and kills the old one.
  If the same refresh request is repeated within 10 seconds (a lost answer, a second tab), the server returns the **same**
  new token again, so a retry is always safe. A refresh token used again after that window is treated as stolen and
  **the whole session is revoked**.
- **Session**: one sign-in on one device. It ends after 30 days without a refresh or 90 days in total (defaults), when the
  user ends it, or when the account is disabled or deleted.

Responses that carry tokens are sent with `Cache-Control: no-store`.

## 3. Rules for every client

### 3.1 One refresh at a time

Rotation makes concurrent refreshes dangerous in `token` mode. Keep a single in-flight promise and let every caller await it:

```ts
// src/lib/auth/session.ts (sketch)
let access: { token: string; expiresAt: number } | null = null;
let inflight: Promise<string | null> | null = null;

export async function accessToken(): Promise<string | null> {
  if (access && Date.now() < access.expiresAt - 30_000) return access.token; // 30 s margin
  return (inflight ??= refresh().finally(() => (inflight = null)));
}

async function refresh(): Promise<string | null> {
  const res = await transport.refresh();            // cookie or token mode, see sections 4 and 5
  if (res.status === 401 || res.status === 403) { await endSession(); return null; }
  if (!res.ok) throw new Error(`refresh failed: ${res.status}`);   // network/5xx: keep the session, retry later
  const body = await res.json();
  access = { token: body.accessToken, expiresAt: Date.now() + body.expiresIn * 1000 };
  return access.token;
}
```

### 3.2 When to refresh

- Before a request when the access token has less than ~30 s left (as above).
- After a `401` on an API call: refresh once, replay the request once. A second `401` means sign-in is needed.
- Not on a timer in a background tab. Refresh when the token is needed; an idle tab costs nothing.
- Work out the expiry from `expiresIn` at the moment the response arrives (as in the sketch). Do not read the JWT `exp` and compare it with the device clock: the two clocks can differ by minutes.

### 3.3 Failure handling

| Refresh result | Meaning | Do |
| --- | --- | --- |
| `200` | new tokens | store them (token mode: persist the new refresh token **before** using the access token) |
| `401` | session ended (expired, revoked, reuse detected, user disabled) | clear everything, show sign-in |
| `403` | cookie mode only: missing `X-Delta-CSRF` or origin not listed | configuration bug, do not loop |
| `429`, `5xx`, network error | transient | keep the session, retry with backoff (1 s, 2 s, 4 s, ... up to 30 s). Retrying the same refresh token is safe for 10 s; after a longer outage the retry may find the session revoked, which is the `401` row |

A web build in `token` mode with the refresh token in memory only signs the user out on every reload. That is the
price of not exposing a refresh token to scripts when cookies are not available; say so in the UI ("keep me signed in
needs the hosted server"), or send the user to the Tauri app.

### 3.4 Sign out

Call `POST /auth/logout` (cookie or `refreshToken` body), then wipe the access token, the refresh token and any cached
per-user data, close the WebSocket, and navigate to the sign-in page. Do this even if the request fails. Settings should
list `GET /auth/sessions` with a "sign out" button per row (`DELETE /auth/sessions/{id}`), the current one marked by `current`.

### 3.5 Several tabs and windows

- Cookie mode: tabs share the cookie, and the 10-second window absorbs simultaneous refreshes. Keep the access token per
  tab; do not broadcast it.
- Token mode on the web (memory only): each tab has its own session, so each tab signs in separately. Do not share the
  refresh token between tabs through storage or `BroadcastChannel`.
- Tauri with several windows: refresh in Rust behind one mutex (4.2), so all windows share one refresh at a time.

## 4. Tauri 2 (token mode)

### 4.1 Transport

Use the Tauri HTTP plugin from the webview, or better the Rust side, for requests to the Delta server, so the calls
are independent of the webview's CORS and cookie rules. Keep the HTTP scope narrow: only the server origins the user
configured (`DELTA_SERVERS`). A server added at runtime needs its origin added to that scope.

### 4.2 Keep the refresh token out of JavaScript

The existing client already stores the session token in the OS keyring. For the refresh token, go one step further and
make the keyring an implementation detail of Rust:

- Rust commands: `auth_login(server, credentials)`, `auth_refresh(server)`, `auth_logout(server)`.
- `auth_login` calls `POST /v1/auth/login` with `"session": "token"`, stores `refreshToken` in the keyring under a key
  that includes the server origin and the user id, and returns **only** `{ accessToken, expiresIn, sessionId }` to JS.
- `auth_refresh` reads the refresh token, calls `POST /v1/auth/refresh`, writes the new refresh token to the keyring,
  and returns the access token. Guard it with a mutex per server.
- If JS only ever receives access tokens, a script injected into the webview can use the session for at most
  `expiresIn` seconds after it is cut off, and can never export the long-lived secret.

Do not expose a generic "read keyring entry" command to the webview. (This part is a design sketch; the Rust side
has not been compiled here.)

### 4.3 Multiple servers

One keyring entry per `(server origin, user id)`. Switching server must not reuse an access token from another server.
Remove the entry on logout and when the user removes the server.

## 5. Web build

### 5.1 Cookie mode (same site as the API)

Operator side (`.env` of the server):

```
AUTH_ALLOWED_ORIGINS=https://app.example.com
AUTH_COOKIE_SAMESITE=strict          # page and API on the same registrable domain, e.g. app.example.com + api.example.com
```

The cookie is host-only on the API host, `HttpOnly`, `Secure`, `Path=/v1/auth`, named `__Secure-delta_rt`.

Client side:

```ts
const base = `${apiOrigin}/v1`;                       // always include /v1: the cookie is only sent to /v1/auth/*
const csrf = { 'X-Delta-CSRF': '1' };

login:    fetch(`${base}/auth/login`,   { method: 'POST', credentials: 'include',
            headers: { 'Content-Type': 'application/json', ...csrf },
            body: JSON.stringify({ username, password, session: 'cookie' }) });
refresh:  fetch(`${base}/auth/refresh`, { method: 'POST', credentials: 'include', headers: csrf });
logout:   fetch(`${base}/auth/logout`,  { method: 'POST', credentials: 'include', headers: csrf });
```

- API calls use the Bearer header only; they do not need `credentials: 'include'`.
- The page's origin must be listed in `AUTH_ALLOWED_ORIGINS`, exactly (scheme, host, port).
- "Same site" is about the registrable domain, not the port: `localhost:1420` and `localhost:7831` are same-site,
  `localhost` and `127.0.0.1` are not.
- A page on another registrable domain needs `AUTH_COOKIE_SAMESITE=none`. Browsers increasingly block such third-party
  cookies, so do not rely on it for the public web build.

Development against a local server:

```
DELTA_SERVERS="http://localhost:7831" pnpm dev          # open http://localhost:1420, not 127.0.0.1
AUTH_ALLOWED_ORIGINS=http://localhost:1420
AUTH_COOKIE_SECURE=false                                 # dev only; the cookie is then named delta_rt
AUTH_COOKIE_SAMESITE=lax
```

Safari has historically refused `Secure` cookies on plain `http://localhost`. If cookie mode misbehaves there, test in Chrome or
Firefox, or put the server behind local HTTPS.

### 5.2 Token mode on the web (other servers)

The login-server picker lets users sign in to servers that are not on the web app's site. A cookie from such a server
would be a third-party cookie, so use `token` mode and hold both tokens in memory (3.3). Offer persistent sign-in only
on servers whose site matches the page, and in the Tauri app.

### 5.3 Backend-for-frontend (optional, not needed for the static build)

The static build has no server, so a BFF means hosting one next to it (for example a small Node or edge service on the
same origin). It would:

1. call the Delta API in `token` mode and keep the refresh token server-side (or in an encrypted `__Host-` cookie);
2. give the browser only an opaque `__Host-` `HttpOnly` `SameSite=Strict` session cookie for the BFF;
3. attach `Authorization: Bearer` when it proxies REST calls, refreshing with the same single-flight rule;
4. proxy the WebSocket, or expose `GET /bff/ws-token` that returns a fresh access token for IDENTIFY (it is short-lived
   and the page keeps it in memory).

This gives the strongest isolation for the hosted web build, at the cost of running and securing the BFF. It is the right
choice if the hosted build ever has to hold sessions across reloads for many servers.

## 6. WebSocket

- Send IDENTIFY with the **current access token** (`{"op":7,"d":{"type":"Bearer","token":"<accessToken>","deviceId":"..."}}`).
  The token is checked once, at IDENTIFY; the socket stays open after it expires.
- Reconnect with a fresh token: call `accessToken()` (3.1) before every reconnect, not only the first connect.
- Close code `4001`: refresh once and reconnect once. If that fails again, the session is over: sign out. (The current
  `realtime.ts` stops retrying on `4001`; it should refresh first.)
- The server does not close sockets when a session is revoked. After a "sign out everywhere", close your own socket.
- Never put a token in the WebSocket URL.

## 7. Content Security Policy and CORS

- `connect-src` must list the API origins (already derived from `DELTA_SERVERS`).
- Keep `script-src 'self'`; no inline scripts, no `eval`. This is what makes keeping tokens in memory meaningful.
- The server answers credentialed CORS only for `AUTH_ALLOWED_ORIGINS`. Other origins still work with the Bearer header,
  without cookies.

## 8. Rolling it out without breaking installed clients

1. Deploy the server with `AUTH_LEGACY_TOKENS=true` (the default). Old clients keep working with their one-year token.
2. Ship the new client. At sign-in it sends `"session"`. A server that predates sessions ignores the field and answers
   `{ "token": ... }`; if the response has no `accessToken`, fall back to the legacy flow and store `token` as before.
3. Until legacy tokens are turned off, signed-in users keep their existing one-year token and nothing changes for them.
   There is no way to exchange a legacy token for a session, so they move to sessions the next time they sign in.
4. When the old clients are gone, set `AUTH_LEGACY_TOKENS=false`. Every remaining one-year token stops working at once and
   its holder gets `401` and must sign in again. Rotating `JWT_SECRET` also ends all tokens and sessions immediately; use
   it as an emergency switch.

## 9. Client checklist

- [ ] Tokens never in `localStorage`, `sessionStorage`, IndexedDB, URLs, logs or error reports.
- [ ] One in-flight refresh; persist the new refresh token before using the new access token (token mode).
- [ ] `401` handling: refresh once, replay once, then sign out. No refresh loops on `401`/`403`.
- [ ] Cookie mode: `credentials: 'include'` and `X-Delta-CSRF: 1` on login, refresh and logout; `/v1` prefix.
- [ ] Tauri: refresh token only in Rust/keyring; webview gets access tokens only.
- [ ] WebSocket: fresh token for every IDENTIFY; one refresh on `4001`.
- [ ] Sign-out calls `/auth/logout`, wipes memory and caches, closes the socket.
- [ ] Settings shows `GET /auth/sessions` and can end any of them.
- [ ] Tests (alongside `tests/session.test.mts`): single-flight refresh, replay after `401`, refresh failure ends the
      session, transient failure keeps it, legacy fallback when `accessToken` is missing, no token written to storage.

## 10. Limits to be aware of

- An access token outlives its session by up to `AUTH_ACCESS_TTL` (10 minutes by default). Lower it if that is too long;
  each halving doubles the refresh traffic.
- An open WebSocket survives a revoked session until it disconnects.
- The refresh response may be retried safely for 10 seconds. A client that was offline longer after a lost response
  may find its session revoked and must sign in again.
- At most 25 live sessions per user; creating another ends the least recently used.
