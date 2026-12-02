# Delta (Go)

Go rewrite of the Delta chat backend. It follows the layout of
[`deltaapp/deltago`](https://github.com/deltaapp/deltago) (Gin, module
`deltaapp.net/server`, `routes/` packages, `bin/build`) and replaces the
original TypeScript/Express/MongoDB/Socket.io stack with Gin, PostgreSQL,
Redis and native WebSockets.

## Services needed

1. **PostgreSQL** – all application data. Tables are created automatically on
   startup from `internal/store/migrations`.
2. **Redis** – cache for the GIF proxy (12 hour TTL, fail-open).
3. Docker (optional) – `compose.yaml` starts the server, PostgreSQL and Redis.

## Quick start

```sh
cp .env.example .env        # then fill in the values
go mod tidy                 # first time only: resolves dependencies, writes go.sum
go test ./...
bin/build                   # builds build/server
./build/server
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
| `GIF_*`, `TENOR_API_KEY` | no | baseline GIF provider, see [GIF provider](#gif-provider) |
| `DELTA_METRICS_ADDR`, `DELTA_METRICS_ALLOW_REMOTE`, `DELTA_METRICS_TOKEN` | no | Prometheus exporter, see [METRICS.md](METRICS.md) |

The full contract, with request and response schemas, is in [openapi.yaml](openapi.yaml) (OpenAPI 3.1). A test fails if a route and the spec disagree.

## GIF provider

The GIF route is a cached proxy for any provider that answers like Tenor v2
(the client picker reads `{next, results[]}` and `{tags[]}`). The baseline
comes from the environment; staff can change it at runtime without a restart.

| Variable | Default | Meaning |
| --- | --- | --- |
| `GIF_ENABLED` | on when a key is set | switch the route on or off |
| `GIF_PROVIDER` | `Tenor` | name shown as "GIFs by …" |
| `GIF_BASE_URL` | `https://tenor.googleapis.com` | provider origin |
| `GIF_API_KEY` (alias `TENOR_API_KEY`) | | sent as query parameter and/or header |
| `GIF_KEY_PARAM` / `GIF_KEY_HEADER` | `key` / none | where the key goes |
| `GIF_SEARCH_PATH` / `GIF_SEARCH_PARAMS` | `/v2/search` / `media_filter=tinygif,gif&limit=20` | |
| `GIF_QUERY_PARAM` / `GIF_NEXT_PARAM` | `q` / `pos` | search text and pagination cursor names |
| `GIF_CATEGORIES_PATH` / `GIF_CATEGORIES_PARAMS` | `/v2/categories` / `type=featured` | empty path = no categories |

Staff (role `STAFF`) change it with `PATCH /admin/gif`, a JSON object with any
of `enabled, provider, baseUrl, apiKey, keyParam, keyHeader, searchPath,
searchParams, queryParam, nextParam, categoriesPath, categoriesParams`.
Omitted fields keep their value, `""` clears one, `DELETE /admin/gif` goes back
to the environment. The override is stored in PostgreSQL (`gif_settings`) and
other instances pick it up within 30 seconds. The API key is write-only: `GET`
shows only `apiKeySet`. Only staff can point the server at a provider URL, so
treat that role as trusted (the server will call whatever origin it is given).

## Metrics

Off by default; enable a separate Prometheus listener with
`DELTA_METRICS_ADDR=127.0.0.1:9464` (optionally `DELTA_METRICS_TOKEN`). Same
conventions as the client's metrics page. Everything is documented in
[METRICS.md](METRICS.md).

## Notes to remember

- `u{id}` → user, `c{id}` → channel, `g{id}` → guild, `m{id}` → message
- `GET /healthz` returns 200 only when PostgreSQL and Redis both answer.
- Rate-limit keys use the client IP from `CF-Connecting-IP` (as in the
  `deltago` reference, `gin.PlatformCloudflare`). Run it behind Cloudflare, or
  change `TrustedPlatform` in `main.go`, otherwise that header can be spoofed.

## REST API

Served under `/v1` and at the root. Authenticate with `Authorization: Bearer <token>`.

| Method | Path | Notes |
| --- | --- | --- |
| POST | `/auth/register` | `{username, password, handle?}` → `{token}` |
| POST | `/auth/login` | `{username \| handle, password}` → `{token}` |
| GET | `/users/:userId` | `@me` returns your private data |
| PATCH | `/users/@me` | placeholder, as in the original |
| DELETE | `/users/:userId` | staff only, soft delete |
| GET | `/guilds/:guildId` | public info, or full data for members |
| GET | `/guilds/:guildId/channels` | `?page=` |
| GET/POST | `/guilds/:guildId/members` | list / join |
| GET | `/channels/:guildId/:channelId/messages` | exactly one of `?page=`, `?after=`, `?before=`, `?around=` |
| GET | `/channels/:guildId/:channelId/:messageId` | |
| POST | `/channels/:guildId/:channelId/messages` | `{content?, embeds?, ephemeral?}` |
| DELETE | `/channels/:guildId/:channelId/messages/:messageId` | author, guild owner or staff |
| GET | `/info` | `{name, gif:{enabled, provider, endpoint}}` for clients |
| POST | `/gif` | `{query, next?}` or `{path, next?}` → provider JSON (`{next, results[]}`) |
| GET | `/gif` | categories → `{tags[]}` |
| GET/PATCH/DELETE | `/admin/gif` | staff only: view, change or reset the GIF provider |

`/tenor` is kept as an alias of `/gif` for clients that predate `/info`.

Switched off, as in the original (rate limit 0 → always `429`): `DELETE
/guilds/:guildId/members`, `POST /guilds`, `DELETE /guilds/:guildId`.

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

`/channels/@me/:channelId/messages…` is an alias of the `/direct` message
routes. Requests that read or send DMs carry `X-Delta-Device: <device id>`;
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

The Socket.io server was replaced by native WebSockets at `GET /ws`
(a **breaking change for the existing frontend client**). Frames are JSON
`{"op": <int>, "d": <payload>}`.

| Op | Name | Direction | Payload |
| --- | --- | --- | --- |
| 7 | IDENTIFY | client → server | `{"type":"Bearer","token":"…"}` – must be the first frame (10 s timeout) |
| 0 | HELLO | server → client | `{"unreadMessages": {channelId: n} \| 0}` |
| 1 | JOIN | both | client: `{"channels":[…]}`; server reply: `{"joined":[…]}` |
| 2 | LEAVE | client → server | `{"channels":[…]}` |
| 3 | MESSAGE_CREATE | server → client | message |
| 5 | MESSAGE_DELETE | server → client | `{"id": "m…"}` |
| 6 | MENTION | server → client | message (sent to the mentioned user) |

Auth failures close the socket with code `4001`. Liveness uses native
ping/pong: the server pings every 5 s and drops clients that don't answer
within 4 s.

## Differences from the TypeScript original

Approved changes:

- MongoDB → PostgreSQL; Redis only for the GIF cache. The Tenor route became a generic, admin-configurable GIF route (`/gif`, `/tenor` alias) and `/info` plus a Prometheus exporter were added.
- Socket.io → native WebSocket protocol above.
- Tokens are HS256 JWTs signed with `JWT_SECRET` and **always verified**; they
  no longer contain the password hash. All old tokens are invalid, so users
  log in again. The original only decoded tokens and signed them with the
  user's raw password.
- Bug fixes: requests without an `Authorization` header are no longer all
  rejected with 401 (public guild info is reachable again); joining/leaving a
  guild now actually persists; the PUBLIC channel-permission check no longer
  has an operator-precedence bug; guild creation completes before returning.
- Extras: validated config, graceful shutdown, `/healthz`, multi-stage
  Dockerfile, unit tests.

Small related fixes made while porting (the original behaviour was a bug or
unreachable): unknown routes return 404 instead of 500; fetching a single
message now responds instead of hanging; message/channel lookups are scoped to
the guild in the URL; a client can't override the provider key parameter;
`POST /guilds` takes the owner from the token instead of the request body;
a message that is empty after trimming returns 400 instead of 500.

## Data migration

Import a `mongodump` of the old server with
[`scripts/migrate_mongo_to_postgres.py`](scripts/migrate_mongo_to_postgres.py)
(`pip install pymongo psycopg2-binary`; no MongoDB server needed):

```sh
mongodump --db delta --out dump
./scripts/migrate_mongo_to_postgres.py dump/delta --database-url "$DATABASE_URL" --dry-run
./scripts/migrate_mongo_to_postgres.py dump/delta --database-url "$DATABASE_URL"
```

Start the Go server once first so the tables exist. Passwords carry over, but
old auth tokens do not, so everyone logs in again.

## Tests

```sh
go test ./...
```

Unit tests cover snowflake ids, role bitmasks, username/avatar helpers, config
validation, the rate limiter, mention parsing, response formatters and the
GIF provider settings, path validator and cache, and the metrics registry
(guard rails, listener, and a check that METRICS.md lists every metric).
