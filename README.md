# Delta server

Backend of the Delta chat app: guilds and channels, end-to-end encrypted direct
messages, a cached GIF proxy and a native WebSocket for realtime events. Built
with Go (Gin), PostgreSQL and Redis. The API is described in
[openapi.yaml](openapi.yaml) (OpenAPI 3.1, ready for viewers such as Scalar).

## Services needed

1. **PostgreSQL** – all application data. Tables are created automatically on
   startup from `internal/store/migrations`.
2. **Redis** – cache for the GIF proxy (12 hour TTL, fail-open).
3. **NudeNet scanner** – optional CPU-only image moderation service, enabled in the bundled Compose stack.

## Quick start

```sh
cp .env.example .env        # then fill in the values
go test ./...
go build -o server .
./server
```

With Docker:

```sh
docker network create prom  # once; compose expects the monitoring network
docker compose up --build
```

## Configuration

All settings come from environment variables (a `.env` file in the working
directory is loaded if present; real environment variables win). The server
refuses to start and lists everything that is wrong if a required value is
missing or malformed. See `.env.example`.

| Variable | Required | Notes |
| --- | --- | --- |
| `PORT` | no | default `7831` |
| `API_ORIGIN` | yes | bare host used in avatar URLs |
| `SERVER_NAME` | no | display name in `GET /info`, default `Delta` |
| `DATABASE_URL` | yes | `postgres://…` |
| `REDIS_URL` | yes | `redis://…/<db>` |
| `JWT_SECRET` | yes | ≥ 32 bytes; changing it logs everyone out |
| `DEFAULT_GUILD_ID` | no | guild every new user joins |
| `DM_RETENTION_DAYS` | no | delete encrypted DMs older than N days (0–3650, default 0 = off) |
| `GIF_*` | no | baseline GIF provider, see [GIF provider](#gif-provider) |
| `NSFW_SCANNER_URL` | no | private image-scanner base URL; empty disables `/v1/moderation/scan` |
| `DELTA_METRICS_ADDR`, `DELTA_METRICS_ALLOW_REMOTE`, `DELTA_METRICS_TOKEN` | no | Prometheus exporter, see [METRICS.md](METRICS.md) |

The full contract, with request and response schemas, is in [openapi.yaml](openapi.yaml). A test fails if a route and the spec disagree.

## Clustering

Several instances can serve one deployment, as long as they share the same PostgreSQL and Redis. They may run on
one host (same IP, different ports), on different hosts of one network, or as containers with private addresses:
coordination goes only through PostgreSQL and Redis, never instance to instance.

- **Worker slot.** Each process claims a free slot 0-31 (a 30 s lease in table `cluster_nodes`, renewed every 10 s,
  released on clean shutdown) and writes it into every snowflake id (`time<<22 | worker<<17 | sequence<<12 | random`),
  so instances never produce the same id. A cluster therefore has at most 32 instances. `CLUSTER_WORKER_ID` pins a slot.
- **Auto detection.** The instance id is random per process (not IP based). The advertised address is detected from the
  default route (private IPv4 preferred); override with `CLUSTER_ADVERTISE_ADDR`. `GET /v1/admin/cluster` (staff) lists the instances.
- **Realtime and limits.** Websocket events are relayed through Redis pub/sub, rate limits are counted in Redis, and the
  background sweeper runs on one instance at a time (PostgreSQL advisory lock). If Redis is down, each instance falls back to
  its own clients and its own limits.

Known limits:

- **Frozen process.** If a process is paused for longer than the 30 s lease (a stopped VM, a debugger, heavy swapping),
  another instance may take its slot. The paused instance notices at its next heartbeat and moves to a new slot, but
  ids it made in between can briefly carry the lost slot. Ids stay unique in practice because of the sequence and random
  bits, but the guarantee between two instances is only strict while each one holds its lease.
- **Rolling deploys.** Shared rate limits are keyed by a per-route number that depends on route registration order.
  While instances of two builds that register routes in a different order run together, a route's budget can
  briefly be split or mixed with another route's. It settles once every instance runs the same build.

## Sessions and tokens

Clients sign in with `"session": "cookie"` or `"session": "token"` (login and register) and get a **short-lived access
token** (10 minutes by default) plus a **rotating refresh token**:

- The refresh token is opaque and only its SHA-256 is stored. Each `POST /v1/auth/refresh` replaces it. The previous one
  is accepted once more for 10 seconds (a retry or a second tab); any later reuse revokes the whole session.
- `cookie` sessions keep the refresh token in an `HttpOnly`, `Secure`, `SameSite=Strict` cookie that page scripts cannot
  read. They are **off until `AUTH_ALLOWED_ORIGINS` lists the web origins** that may use them, they need the header
  `X-Delta-CSRF: 1`, and the `Origin` of the request must be listed. `token` sessions return the refresh token in the body,
  for native apps (keep it in the OS keychain) and for a backend-for-frontend.
- Sessions end after `AUTH_SESSION_IDLE_DAYS` without use or `AUTH_SESSION_MAX_DAYS` in total, at most 25 per user.
  `GET /v1/auth/sessions` lists them, `DELETE /v1/auth/sessions/{id}` and `POST /v1/auth/logout` end them.
- CORS no longer sends `Access-Control-Allow-Credentials` to arbitrary origins, only to the listed ones.
- `session` is required on login and register; there is no long-lived token. Changing `JWT_SECRET` ends every token
  and session at once. Deleting or disabling an account revokes its sessions.

Limits: an access token that was already issued stays valid until it expires, even after its session is revoked, so keep
`AUTH_ACCESS_TTL` short. An open WebSocket is not closed when its session ends. See
[docs/AUTH_CLIENTS.md](docs/AUTH_CLIENTS.md) for how the web and Tauri clients should use this.

## GIF provider

The GIF route is a cached proxy for any provider that answers like Tenor v2
(the GIF picker reads `{next, results[]}` and `{tags[]}`). The baseline
comes from the environment; staff can change it at runtime without a restart.

| Variable | Default | Meaning |
| --- | --- | --- |
| `GIF_ENABLED` | on when a key is set | switch the route on or off |
| `GIF_PROVIDER` | `Tenor` | name shown as "GIFs by …" |
| `GIF_BASE_URL` | `https://tenor.googleapis.com` | provider origin |
| `GIF_API_KEY` | | sent as query parameter and/or header |
| `GIF_KEY_PARAM` / `GIF_KEY_HEADER` | `key` / none | where the key goes |
| `GIF_SEARCH_PATH` / `GIF_SEARCH_PARAMS` | `/v2/search` / `media_filter=tinygif,gif&limit=20` | |
| `GIF_QUERY_PARAM` / `GIF_NEXT_PARAM` | `q` / `pos` | search text and pagination cursor names |
| `GIF_CATEGORIES_PATH` / `GIF_CATEGORIES_PARAMS` | `/v2/categories` / `type=featured` | empty path = no categories |

Staff (role `STAFF`) change it with `PATCH /v1/admin/gif`, a JSON object with any
of `enabled, provider, baseUrl, apiKey, keyParam, keyHeader, searchPath,
searchParams, queryParam, nextParam, categoriesPath, categoriesParams`.
Omitted fields keep their value, `""` clears one, `DELETE /admin/gif` goes back
to the environment. The override is stored in PostgreSQL (`gif_settings`) and
other instances pick it up within 30 seconds. The API key is write-only: `GET`
shows only `apiKeySet`. Only staff can point the server at a provider URL, so
treat that role as trusted (the server will call whatever origin it is given).

## Metrics

Off by default; enable a separate Prometheus listener with
`DELTA_METRICS_ADDR=127.0.0.1:9464` (optionally `DELTA_METRICS_TOKEN`).
Everything is documented in [METRICS.md](METRICS.md).

## Notes to remember

- `u{id}` → user, `c{id}` → channel, `g{id}` → guild, `m{id}` → message
- `GET /healthz` returns 200 only when PostgreSQL and Redis both answer.
- Rate-limit keys use the client IP from `CF-Connecting-IP`
  (`gin.PlatformCloudflare`). Run it behind Cloudflare, or change
  `TrustedPlatform` in `main.go`, otherwise that header can be spoofed.

## REST API

Every route lives under `/v1` (see *Versioning* below). Authenticate with
`Authorization: Bearer <token>`.

| Method | Path | Notes |
| --- | --- | --- |
| POST | `/auth/register` | `{username, password, handle?, session}` → `{accessToken, tokenType, expiresIn, sessionId, refreshToken?}` |
| POST | `/auth/login` | `{username \| handle, password, session}` → same as register |
| POST | `/auth/refresh` | `{refreshToken}` (token sessions) or the cookie (cookie sessions) → new `accessToken` and refresh token |
| POST | `/auth/logout` | `{refreshToken}` or the cookie → `204`, ends the session |
| GET | `/auth/sessions` | the user's live sessions |
| DELETE | `/auth/sessions/{id}` | end one session → `204` |
| GET | `/info` | `{name, gif:{enabled, provider, endpoint}, api:{version, supported}}` |
| GET | `/users/:userId` | `@me` returns your private data |
| PATCH | `/users/@me` | change `username` and/or `avatar` (URL, `null` = default) |
| DELETE | `/users/:userId` | staff only, soft delete |
| POST | `/guilds` | `{name, icon?}` → new guild owned by you, with a `general` channel (max 10 owned) |
| GET | `/guilds/:guildId` | public info, or full data for members |
| DELETE | `/guilds/:guildId` | owner only, soft delete |
| GET | `/guilds/:guildId/channels` | `?page=` |
| GET/POST/DELETE | `/guilds/:guildId/members` | list / join / leave (the owner cannot leave) |
| GET | `/channels/:guildId/:channelId/messages` | exactly one of `?page=`, `?after=`, `?before=`, `?around=` |
| GET | `/channels/:guildId/:channelId/:messageId` | |
| POST | `/channels/:guildId/:channelId/messages` | `{content?, embeds?, ephemeral?}` |
| DELETE | `/channels/:guildId/:channelId/messages/:messageId` | author, guild owner or staff |
| POST | `/gif` | `{query, next?}` or `{path, next?}` → provider JSON (`{next, results[]}`) |
| GET | `/gif` | categories → `{tags[]}` |
| GET/PATCH/DELETE | `/admin/gif` | staff only: view, change or reset the GIF provider |
| GET | `/ws` | WebSocket, see below |

`GET /healthz` and the static files under `/images` are not versioned.

### Versioning

The version is part of the path (`/v1/guilds/:guildId`). Within a version only
compatible changes happen (new routes, new optional fields); anything breaking
goes to a new prefix that is served next to the old one. `GET /v1/info` lists
`api.supported`, and every response has an `X-Delta-API-Version` header.
A path without a prefix is answered by the default version, so `/guilds/g1`
and `/v1/guilds/g1` are the same request; clients should send the prefix.
The code keeps the version in one place (`httpx.APIVersion`) and the routes in
`routes/main.go`; a second version is a second route group.

### End-to-end encrypted direct messages

Direct messages are end-to-end encrypted (Signal-style: X3DH + Double Ratchet,
done entirely by the client). The server only stores public keys and one
ciphertext **envelope per receiving device**; it cannot read a DM, records no
read receipts and keeps no message counter for DMs. Public guild channels stay
plaintext. Group/private-channel encryption (MLS) is not part of this phase.

| Method | Path | Notes |
|---|---|---|
| POST / GET | `/devices` | register this device with its public keys / list your devices |
| PUT | `/devices/:deviceId/keys` | rotate signed prekey, add one-time prekeys |
| DELETE | `/devices/:deviceId` | remove a device |
| GET | `/users/:userId/keys` | prekey bundles, one per device (consumes one-time prekeys; shared guild required) |
| PUT / GET / DELETE | `/keys/backup` | opaque, client-encrypted key backup |
| GET / POST | `/direct` | list DM channels / open one with `{userId}` (shared guild required) |
| GET | `/direct/:channelId` | the channel |
| GET / POST | `/direct/:channelId/messages` | history (`?before=&limit=`) / send `{envelopes[], commitment, expiresIn?}` |
| DELETE | `/direct/:channelId/messages/:messageId` | author only |
| POST | `/reports` | report a guild or DM message |
| GET / GET / PATCH | `/admin/reports[/:reportId]` | staff queue |

Requests that read or send DMs carry `X-Delta-Device: <device id>`;
the WebSocket `IDENTIFY` may carry `deviceId` (unknown → close code `4004`) to
receive per-device ciphertext in `MESSAGE_CREATE`.

Sending needs an envelope for **every device of both people except the sending
one**; if the list is stale the server answers `409 {missing[], extra[]}` and
stores nothing. Messages can disappear (`expiresIn`, seconds) and the server can
delete all encrypted messages after `DM_RETENTION_DAYS`.

**Moderation:** staff cannot read encrypted DMs. A participant can report one
with `POST /reports` by revealing the plaintext and its *franking key*; the
server checks them against the sender's commitment (`HMAC-SHA256(key,
plaintext)`, bound by a server tag to message, channel and author), so a
report cannot invent what someone said. Reports keep their own copy of the
evidence.

## WebSocket protocol

Native WebSocket at `GET /v1/ws`. Frames are JSON `{"op": <int>, "d": <payload>}`.

| Op | Name | Direction | Payload |
| --- | --- | --- | --- |
| 7 | IDENTIFY | client → server | `{"type":"Bearer","token":"…","deviceId":"…?"}` – must be the first frame (10 s timeout) |
| 0 | HELLO | server → client | `{"unreadMessages": {channelId: n} \| 0}` |
| 1 | JOIN | both | client: `{"channels":[…]}`; server reply: `{"joined":[…]}` |
| 2 | LEAVE | client → server | `{"channels":[…]}` |
| 3 | MESSAGE_CREATE | server → client | message |
| 5 | MESSAGE_DELETE | server → client | `{"id": "m…", "channelId"?: "c…"}` |
| 6 | MENTION | server → client | message (sent to the mentioned user) |

Auth failures close the socket with code `4001`, an unknown `deviceId` with
`4004`. Liveness uses native ping/pong: the server pings every 5 s and drops
clients that don't answer within 4 s.

## Security notes

- Access tokens are HS256 JWTs signed with `JWT_SECRET` and always verified; they
  contain only the user id, the handle and the session id. Refresh tokens are random,
  stored only as a hash, rotated on every use, and a reused one ends its session
  (see [Sessions and tokens](#sessions-and-tokens)).
- Only staff can point the GIF proxy at a provider URL; treat that role as trusted.
- Staff cannot read end-to-end encrypted direct messages.

## Data migration

Import a `mongodump` of a previous MongoDB-based Delta server with
[`scripts/migrate_mongo_to_postgres.py`](scripts/migrate_mongo_to_postgres.py)
(`pip install pymongo psycopg2-binary`; no MongoDB server needed):

```sh
mongodump --db delta --out dump
./scripts/migrate_mongo_to_postgres.py dump/delta --database-url "$DATABASE_URL" --dry-run
./scripts/migrate_mongo_to_postgres.py dump/delta --database-url "$DATABASE_URL"
```

Start the server once first so the tables exist. Passwords carry over, but
old auth tokens do not, so everyone logs in again.

## Tests

```sh
go test ./...
```

Unit tests cover snowflake ids, role bitmasks, username/avatar helpers, config
validation, the rate limiter, mention parsing, response formatters and the
GIF provider settings, path validator and cache, and the metrics registry
(guard rails, listener, and a check that METRICS.md lists every metric).


## Image NSFW scanning

Delta can run a separate CPU-only NudeNet service and expose it through the
authenticated `POST /v1/moderation/scan` route. The Go API relays uploaded image
bytes to the private scanner container; the scanner is not published to the
host network.

### Docker Compose

1. Copy `.env.example` to `.env` and set the required Delta secrets.
2. Keep `NSFW_SCANNER_URL=http://nsfw-scanner:8090` (Compose sets this for the
   Delta container automatically).
3. Start the stack with `docker compose up -d --build`.

The scanner uses NudeNet 320n with CPU inference, one worker and one concurrent
inference. Compose caps its CPU allocation at 1.5 cores. The model is loaded
inside the scanner container, not the Go process. Initial image build downloads
the Python packages; after the image is built, inference is local.

### API usage

Send an authenticated multipart upload:

```bash
curl -X POST http://localhost:7831/v1/moderation/scan \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -F "file=@image.jpg"
```

The response contains `nsfw`, `decision` (`allow` or `block`), `threshold`,
`max_explicit_score`, and `detections`. Maximum upload size is 12 MiB. The route
accepts image bytes only; it does not fetch arbitrary URLs and does not store
the uploaded image.

Clients should scan an image before publishing or attaching it, and only
continue on `decision: "allow"`. A scanner error or unavailable scanner returns
HTTP 503 and must not be interpreted as approval. This is a preflight endpoint:
it does not stop a modified client from bypassing the route. To enforce
moderation server-side, future media uploads must pass through a server-owned
upload/storage route that scans bytes before storing or returning an attachable
media ID. Existing message embeds are URL references, so Delta cannot safely
scan arbitrary remote image URLs at message-send time.

The scanner detects a limited set of exposed-body-part classes. An `allow`
result is not a guarantee that an image is safe, and the threshold should be
calibrated against a labelled dataset for the intended policy. The scanner
container is private to the Compose network; do not publish port 8090.

The route scans only image bytes submitted to it. It does not inspect encrypted
DM payloads: Delta's E2EE design keeps those contents unavailable to the server.
It also does not automatically intercept existing message embeds, which are
remote URL references rather than uploaded media bytes.
