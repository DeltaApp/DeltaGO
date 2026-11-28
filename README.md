# Delta (Go)

Go rewrite of the Delta chat backend. It follows the layout of
[`deltaapp/deltago`](https://github.com/deltaapp/deltago) (Gin, module
`deltaapp.net/server`, `routes/` packages, `bin/build`) and replaces the
original TypeScript/Express/MongoDB/Socket.io stack with Gin, PostgreSQL,
Redis and native WebSockets.

## Services needed

1. **PostgreSQL** – all application data. Tables are created automatically on
   startup from `internal/store/migrations`.
2. **Redis** – cache for the Tenor GIF proxy (12 hour TTL).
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
| `TENOR_API_KEY` | yes | |
| `DATABASE_URL` | yes | `postgres://…` |
| `REDIS_URL` | yes | `redis://…/<db>` |
| `JWT_SECRET` | yes | ≥ 32 bytes; changing it logs everyone out |
| `DEFAULT_GUILD_ID` | no | guild every new user joins |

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
| POST/GET | `/tenor` | cached Tenor proxy |

Switched off, as in the original (rate limit 0 → always `429`): `DELETE
/guilds/:guildId/members`, `POST /guilds`, `DELETE /guilds/:guildId`, and all
`/direct/*` routes.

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

- MongoDB → PostgreSQL; Redis only for the Tenor cache.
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
the guild in the URL; a client can't override the Tenor `key` parameter;
`POST /guilds` takes the owner from the token instead of the request body;
a message that is empty after trimming returns 400 instead of 500.

## Data migration

There is no automatic MongoDB → PostgreSQL data migration. Existing users
would also need to log in again because of the token change.

## Tests

```sh
go test ./...
```

Unit tests cover snowflake ids, role bitmasks, username/avatar helpers, config
validation, the rate limiter, mention parsing, response formatters and the
Tenor path validator/cache.
