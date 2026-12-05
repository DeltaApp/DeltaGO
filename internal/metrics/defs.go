package metrics

// Metric names. They are constants so callers cannot mistype them, and the
// registry only ever accepts names from Defs (the allow-list).
const (
	ServerInfo          = "delta_server_info"
	StartTime           = "delta_server_start_time_seconds"
	HTTPRequests        = "delta_server_http_requests_total"
	HTTPDuration        = "delta_server_http_request_duration_seconds"
	AuthRequests        = "delta_server_auth_requests_total"
	Messages            = "delta_server_messages_total"
	WSConnections       = "delta_server_websocket_connections"
	WSConnects          = "delta_server_websocket_connects_total"
	WSEvents            = "delta_server_websocket_events_total"
	WSSlowDisconnects   = "delta_server_websocket_slow_disconnects_total"
	GIFRequests         = "delta_server_gif_requests_total"
	GIFUpstreamDuration = "delta_server_gif_upstream_duration_seconds"
	DependencyUp        = "delta_server_dependency_up"
	RegisteredUsers     = "delta_server_registered_users"
	Guilds              = "delta_server_guilds"
	MessagesStored      = "delta_server_messages_stored"
	Goroutines          = "delta_server_go_goroutines"
	HeapBytes           = "delta_server_go_heap_bytes"
)

// Defs is the fixed allow-list of metrics. METRICS.md documents each entry;
// a test fails if the two drift apart.
var Defs = []Def{
	{Name: ServerInfo, Kind: Gauge, Labels: []string{"version"},
		Help: "Build information for this Delta server (label version). Always 1."},
	{Name: StartTime, Kind: Gauge,
		Help: "Unix time at which this server process started."},
	{Name: HTTPRequests, Kind: Counter, Labels: []string{"method", "route", "status_class"}, MaxSeries: 200,
		Help: "HTTP requests handled (labels method, route without path parameters, status_class 1xx to 5xx)."},
	{Name: HTTPDuration, Kind: Summary, Labels: []string{"route"}, MaxSeries: 100,
		Help: "Time taken to handle an HTTP request, per route. WebSocket upgrades are not timed."},
	{Name: AuthRequests, Kind: Counter, Labels: []string{"kind", "outcome"},
		Help: "Sign-in, registration, token refresh and sign-out attempts (kind login, register, refresh or logout, outcome ok or error)."},
	{Name: Messages, Kind: Counter, Labels: []string{"event"},
		Help: "Messages created or deleted through the API (label event: created or deleted)."},
	{Name: WSConnections, Kind: Gauge,
		Help: "WebSocket connections that are currently authenticated and open."},
	{Name: WSConnects, Kind: Counter, Labels: []string{"outcome"},
		Help: "WebSocket connection attempts (outcome accepted or rejected)."},
	{Name: WSEvents, Kind: Counter, Labels: []string{"event"},
		Help: "Realtime events queued to clients, counted once per recipient (label event)."},
	{Name: WSSlowDisconnects, Kind: Counter,
		Help: "WebSocket clients disconnected because they could not keep up with events."},
	{Name: GIFRequests, Kind: Counter, Labels: []string{"kind", "outcome"},
		Help: "GIF proxy requests (kind search or categories, outcome hit, miss, error or disabled)."},
	{Name: GIFUpstreamDuration, Kind: Summary,
		Help: "Time the GIF provider took to answer a request that was not served from the cache."},
	{Name: DependencyUp, Kind: Gauge, Labels: []string{"dependency"},
		Help: "1 if the dependency (postgres or redis) answered a check made at scrape time, otherwise 0."},
	{Name: RegisteredUsers, Kind: Gauge,
		Help: "Accounts that exist and are not deleted. Refreshed at most once a minute."},
	{Name: Guilds, Kind: Gauge,
		Help: "Guilds that exist and are not deleted. Refreshed at most once a minute."},
	{Name: MessagesStored, Kind: Gauge,
		Help: "Messages currently stored across all channels. Refreshed at most once a minute."},
	{Name: Goroutines, Kind: Gauge,
		Help: "Number of goroutines in the server process."},
	{Name: HeapBytes, Kind: Gauge,
		Help: "Bytes of allocated heap objects in the server process."},
}
