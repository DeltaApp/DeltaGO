# Metrics

The Delta server can expose **server-side** Prometheus metrics: request rates and latency, WebSocket
connections, message and sign-in counts, GIF proxy health and dependency status. The exporter is
**off by default**, runs on its **own listener** (never on the public API port) and records counts, states and
durations only.

It follows the conventions of the client's [`METRICS.md`](https://github.com/DeltaApp/DeltaApp/blob/redesign-custody-log/METRICS.md):
same environment variables, same endpoint, same text format and the same guard rails. Server metrics use the
`delta_server_` prefix so they never collide with the client's `delta_` metrics, and you can scrape both with
one Prometheus config.

Source of truth: `internal/metrics/defs.go` (the allow-list), `internal/metrics/registry.go` (registry and
guard rails) and `internal/metrics/server.go` (listener). A test fails if this page and `defs.go` disagree.

## Turning it on

| Variable | Effect |
| --- | --- |
| `DELTA_METRICS_ADDR` | Address to listen on, for example `127.0.0.1:9464`. Unset or empty: the exporter is off. |
| `DELTA_METRICS_ALLOW_REMOTE` | Set to `1` to accept a non-loopback address. Without it the exporter refuses to start on one. |
| `DELTA_METRICS_TOKEN` | Optional (server addition). When set, requests must send `Authorization: Bearer <token>`. At least 16 characters. |

```sh
DELTA_METRICS_ADDR=127.0.0.1:9464 ./server
curl http://127.0.0.1:9464/metrics

# with a token
DELTA_METRICS_ADDR=0.0.0.0:9464 DELTA_METRICS_ALLOW_REMOTE=1 DELTA_METRICS_TOKEN=$(openssl rand -hex 24) ./server
curl -H "Authorization: Bearer $DELTA_METRICS_TOKEN" http://host:9464/metrics
```

- Only `GET /metrics` is served. Other paths return 404 and other methods return 405. With a token set, a
  missing or wrong token on `/metrics` returns 401 (other paths stay 404).
- The response is the Prometheus text format, version 0.0.4, with `Cache-Control: no-store`.
- A bad address, a refused non-loopback address or a port that cannot be bound is logged and the exporter
  stays off. The chat server keeps running.
- With the exporter off, every recording call is a no-op.
- The exporter is a separate listener, so the public API (`PORT`) exposes no `/metrics` route at all.

```yaml
# prometheus.yml
scrape_configs:
  - job_name: delta-server
    static_configs:
      - targets: ['127.0.0.1:9464']
    # only if DELTA_METRICS_TOKEN is set:
    authorization:
      credentials: <the token>
```

With docker compose, set `DELTA_METRICS_ADDR=0.0.0.0:9464` and `DELTA_METRICS_ALLOW_REMOTE=1` in `.env` and
scrape `delta-server:9464` from a Prometheus container on the `prom` network. Do not publish the port to the
internet.

## Metric reference

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `delta_server_info` | gauge | `version` | Always `1`. `version` is the build version (`-ldflags "-X main.version=..."`, default `dev`). |
| `delta_server_start_time_seconds` | gauge | none | Unix time the process started. |
| `delta_server_http_requests_total` | counter | `method`, `route`, `status_class` | HTTP requests handled. |
| `delta_server_http_request_duration_seconds` | summary | `route` | Time to handle a request. |
| `delta_server_auth_requests_total` | counter | `kind` = `login` \| `register` \| `refresh` \| `logout`, `outcome` = `ok` \| `error` | Sign-in, registration, token refresh and sign-out attempts. |
| `delta_server_messages_total` | counter | `event` = `created` \| `deleted` | Messages created or deleted through the API. |
| `delta_server_websocket_connections` | gauge | none | Authenticated WebSocket connections open right now. |
| `delta_server_websocket_connects_total` | counter | `outcome` = `accepted` \| `rejected` | WebSocket connection attempts that completed the upgrade. |
| `delta_server_websocket_events_total` | counter | `event` = `hello` \| `join` \| `message_create` \| `message_delete` \| `mention` \| `other` | Realtime events queued to clients, once per recipient. |
| `delta_server_websocket_slow_disconnects_total` | counter | none | Clients dropped because their send buffer was full. |
| `delta_server_gif_requests_total` | counter | `kind` = `search` \| `categories`, `outcome` = `hit` \| `miss` \| `error` \| `disabled` | GIF proxy requests. |
| `delta_server_gif_upstream_duration_seconds` | summary | none | Time the GIF provider took, for requests not served from cache. |
| `delta_server_dependency_up` | gauge | `dependency` = `postgres` \| `redis` | `1` if the dependency answered a check made at scrape time. |
| `delta_server_registered_users` | gauge | none | Accounts that exist and are not deleted. |
| `delta_server_guilds` | gauge | none | Guilds that exist and are not deleted. |
| `delta_server_messages_stored` | gauge | none | Messages currently stored. |
| `delta_server_go_goroutines` | gauge | none | Goroutines in the server process. |
| `delta_server_go_heap_bytes` | gauge | none | Allocated heap bytes. |

Summaries are exported as `_sum` and `_count` (no quantiles), like the client.

### Where each one is recorded

- **`delta_server_info`** and **`delta_server_start_time_seconds`**: written by the exporter itself on every
  scrape.
- **`delta_server_http_requests_total`** and **`delta_server_http_request_duration_seconds`**:
  `httpx.Metrics`, a Gin middleware, after the handler finishes. `route` is the route pattern with the `/v1`
  prefix dropped, `/` turned into `.` and `:` removed (`channels.channelId.messages`), cut to 32 characters;
  concrete IDs never appear. Requests that match no route all use `route="unmatched"`. `method` is `GET`,
  `POST`, `PUT`, `PATCH`, `DELETE` or `other`. `status_class` is `2xx`, `4xx` and so on. Duration is not
  recorded for the WebSocket route (it is open for the whole session). The metrics listener's own requests
  are not counted, and rate-limited (429) and unauthenticated (401) requests are.
- **`delta_server_auth_requests_total`**: `routes/auth`, from the status the handler wrote: any 2xx is `ok`,
  everything else (wrong password, taken name, rate limit hit inside the handler, server error) is `error`.
  Requests rejected by the rate limiter before the handler runs are only in the HTTP metric. Usernames,
  handles and passwords are never recorded.
- **`delta_server_messages_total`**: `routes/api/messages.go`, after a message is stored (`created`) or deleted
  (`deleted`). Direct messages are not enabled in this server, so there is nothing to count for them.
- **`delta_server_websocket_connections`** and **`delta_server_websocket_connects_total`**: `internal/ws`.
  A connection counts as `accepted` once its IDENTIFY frame authenticates and as `rejected` when IDENTIFY
  fails or times out. The gauge goes up when accepted and down when the socket closes. Failed HTTP upgrades
  (for example a non-WebSocket request to `/ws`) are in the HTTP metric only.
- **`delta_server_websocket_events_total`**: `internal/ws`, whenever an event is queued for a client. One
  broadcast to 100 clients adds 100. "Queued" means accepted into the client's buffer, not necessarily read.
- **`delta_server_websocket_slow_disconnects_total`**: `internal/ws`, when a client's 64-frame buffer is full.
- **`delta_server_gif_requests_total`** and **`delta_server_gif_upstream_duration_seconds`**:
  `internal/gif`. `hit` is served from Redis, `miss` was fetched from the provider and cached, `error` means
  the provider failed (duration is still observed), `disabled` means the route is switched off. Requests
  rejected for having no query are not counted. If Redis is down, every request is a `miss` or `error`.
- **`delta_server_dependency_up`**: checked when Prometheus scrapes, with a 2 second limit each, using the same
  checks as `/healthz`. A slow dependency therefore slows the scrape by up to 2 seconds.
- **`delta_server_registered_users`**, **`delta_server_guilds`**, **`delta_server_messages_stored`**: counted
  from PostgreSQL at scrape time but **at most once a minute**; scrapes in between reuse the last values. If
  the count fails, the previous values stay and a warning is logged.
- **`delta_server_go_goroutines`** and **`delta_server_go_heap_bytes`**: read from the Go runtime at scrape time.

### Example output (excerpt)

```text
# HELP delta_server_info Build information for this Delta server (label version). Always 1.
# TYPE delta_server_info gauge
delta_server_info{version="dev"} 1
# HELP delta_server_http_requests_total HTTP requests handled (labels method, route without path parameters, status_class 1xx to 5xx).
# TYPE delta_server_http_requests_total counter
delta_server_http_requests_total{method="GET",route="channels.channelId.messages",status_class="2xx"} 418
delta_server_http_requests_total{method="POST",route="channels.channelId.messages",status_class="2xx"} 97
delta_server_http_requests_total{method="POST",route="gif",status_class="2xx"} 31
# HELP delta_server_websocket_connections WebSocket connections that are currently authenticated and open.
# TYPE delta_server_websocket_connections gauge
delta_server_websocket_connections 14
# HELP delta_server_gif_requests_total GIF proxy requests (kind search or categories, outcome hit, miss, error or disabled).
# TYPE delta_server_gif_requests_total counter
delta_server_gif_requests_total{kind="search",outcome="hit"} 22
delta_server_gif_requests_total{kind="search",outcome="miss"} 9
# HELP delta_server_dependency_up 1 if the dependency (postgres or redis) answered a check made at scrape time, otherwise 0.
# TYPE delta_server_dependency_up gauge
delta_server_dependency_up{dependency="postgres"} 1
delta_server_dependency_up{dependency="redis"} 1
# HELP delta_server_http_request_duration_seconds Time taken to handle an HTTP request, per route. WebSocket upgrades are not timed.
# TYPE delta_server_http_request_duration_seconds summary
delta_server_http_request_duration_seconds_sum{route="gif"} 0.42
delta_server_http_request_duration_seconds_count{route="gif"} 31
```

Metrics with no labels print `0` until recorded. Labelled metrics only show the label combinations that have
actually occurred.

## Guard rails

These are enforced in `internal/metrics/registry.go`, not by convention.

- **Fixed allow-list.** Only the names above exist (`Defs` in `defs.go`). A call with any other name, a label
  name the metric does not declare, or the wrong metric type is ignored, so a bug cannot create new series.
- **Label limits.** At most 4 labels per call. Values must be 1 to 32 characters from `[A-Za-z0-9_.-]`. A call
  that breaks this is dropped whole.
- **Series cap.** Each metric keeps at most 50 label combinations, except `delta_server_http_requests_total`
  (200) and `delta_server_http_request_duration_seconds` (100), which need one per route. New combinations
  beyond the cap are dropped; existing ones keep counting.
- **Value checks.** Gauges and observations must be finite numbers. Observations must also be non-negative.
- **Loopback by default.** Non-loopback addresses (including `:9464`, which means every interface) need
  `DELTA_METRICS_ALLOW_REMOTE=1`. A hostname other than `localhost` counts as non-loopback.
- **Optional authentication.** `DELTA_METRICS_TOKEN` adds a bearer token on the listener, compared in constant
  time. Without it the endpoint has no authentication, as in the client, so keep it on a private network.
- **Nothing identifying.** No user, handle, username, channel, guild or message content, token, API key, IP
  address, GIF search text or server name is ever recorded.

## Compatibility with the client's metrics

| | Client (`METRICS.md` in DeltaApp) | Server (this page) |
| --- | --- | --- |
| Variables | `DELTA_METRICS_ADDR`, `DELTA_METRICS_ALLOW_REMOTE` | the same, plus `DELTA_METRICS_TOKEN` |
| Endpoint and format | `GET /metrics`, text 0.0.4, `no-store`, 404/405 elsewhere | identical |
| Guard rails | allow-list, 4 labels, 32 characters, 50 series, finite values, loopback default | identical (two per-route metrics have higher caps) |
| Names | `delta_app_info`, `delta_messages_total`, ... | `delta_server_...`, so nothing collides |

Because the formats match, one Prometheus job (or one dashboard) can scrape both. For example, compare what
clients saw with what the server did:

```promql
sum(rate(delta_messages_total{direction="sent"}[5m]))          # client side
sum(rate(delta_server_messages_total{event="created"}[5m]))    # server side
```

## Useful queries

```promql
# requests per second by status class
sum by (status_class) (rate(delta_server_http_requests_total[5m]))

# server errors
sum(rate(delta_server_http_requests_total{status_class="5xx"}[5m]))

# average latency per route
sum by (route) (rate(delta_server_http_request_duration_seconds_sum[5m]))
  / sum by (route) (rate(delta_server_http_request_duration_seconds_count[5m]))

# rate limiting kicking in (429s are 4xx)
sum by (route) (rate(delta_server_http_requests_total{status_class="4xx"}[5m]))

# a dependency is down
delta_server_dependency_up == 0

# connected clients
delta_server_websocket_connections

# clients that cannot keep up
increase(delta_server_websocket_slow_disconnects_total[15m]) > 0

# share of failed sign-ins
sum(rate(delta_server_auth_requests_total{outcome="error"}[15m]))
  / sum(rate(delta_server_auth_requests_total[15m]))

# GIF cache hit ratio
sum(rate(delta_server_gif_requests_total{outcome="hit"}[1h]))
  / sum(rate(delta_server_gif_requests_total{outcome=~"hit|miss"}[1h]))

# GIF provider failures
sum(rate(delta_server_gif_requests_total{outcome="error"}[15m])) > 0

# restarts
changes(delta_server_start_time_seconds[1d])
```

## Adding a metric

1. Add a constant and a `Def` (name, kind, help, label names, optional `MaxSeries`) to
   `internal/metrics/defs.go`. Keep the `delta_server_` prefix.
2. Record it with `Inc`, `SetGauge`, `AddGauge` or `Observe` on `d.Metrics` (or `hub.Metrics`). The registry is
   nil-safe, so no `if` is needed. For values read at scrape time, set them in an `OnScrape` hook in `main.go`.
3. Add it to the table above, and say exactly when it is recorded. `go test ./internal/metrics` fails until
   this page and `defs.go` list the same metrics.
4. Keep labels to a small fixed set of values. Never put an ID, a name, a path with parameters or free text in
   a label.
