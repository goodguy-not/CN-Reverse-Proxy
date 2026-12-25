# CN Reverse Proxy

Computer Networks Course Project - Phase 1

A socket-based reverse proxy written in Go for a Docker Compose lab. Phase 1
includes HTTP parsing, routing, request forwarding, response relay, Round Robin
load balancing, per-IP fixed-window rate limiting, raw TCP forwarding for SSH,
and persistent correlated logging.

## Status

### Milestone 1

- Seven Compose services share a bridge network. Inside that network, Docker DNS
  resolves the service names and the two proxy aliases, `alpha.test` and `beta.test`.
- The frontends serve different HTML pages and can each reach the backend's
  health endpoint. The backend returns the original request bytes from
  `POST /echo`.
- The SSH server creates its host keys at startup and allows a non-root lab user
  to log in. Test it directly from either client container.

### Milestone 2

- The proxy loads and validates the JSON configuration before opening sockets.
- The receiver opens separate TCP listeners, dispatches each connection to its
  handler, and shuts down on cancellation.
- The HTTP and TCP/SSH listeners use separate handlers.

### Milestone 3

- The raw HTTP/1.1 parser handles request and response heads and streams
  bodies from the same buffered reader.
- The HTTP handler parses one request, consumes its framed body, and returns
  specific HTTP errors for invalid or unsupported input.

### Milestone 4

- The router matches requests against the configured host, path, and method.
- Request and response encoders rewrite headers and stream framed bodies to a
  caller-provided writer.

### Milestone 5

- The proxy streams requests and final responses over raw TCP connections.
- Both frontends serve their own page at `/balanced` and expose `GET /inspect`
  for the lab header-rewriting demonstration.

### Milestone 6

- Round Robin rotates once per admitted request within the selected upstream group.
- A shared fixed-window limiter returns `429` when a TCP peer IP exhausts its quota.

### Milestone 7

- The TCP listener relays bytes between the client and the configured SSH
  destination, including TCP half-closes in either direction.

### Milestone 8

- The proxy appends correlated HTTP and TCP lifecycle records to a persistent
  JSON Lines log.

## Services

| Service | Role | Address inside the Docker network |
| --- | --- | --- |
| `proxy` | Raw TCP listeners for HTTP and SSH traffic | `proxy:8080`, `proxy:2222` |
| `client1` | Alpine test client with curl and OpenSSH | `client1` |
| `client2` | Alpine test client with curl and OpenSSH | `client2` |
| `frontend1` | Frontend 1 HTML, `GET /backend/health`, and `GET /inspect` | `frontend1:3000` |
| `frontend2` | Frontend 2 HTML, `GET /backend/health`, and `GET /inspect` | `frontend2:3000` |
| `backend` | `GET /health` and `POST /echo` | `backend:3000` |
| `ssh-server` | OpenSSH server with a lab account | `ssh-server:22` |

The proxy publishes `127.0.0.1:18080` and `127.0.0.1:12222` on the Windows host.
The SSH server and demo HTTP services are reachable within the Docker network.

```mermaid
flowchart LR
    host["Windows host"] -->|"127.0.0.1 ports 18080 and 12222"| proxy
    proxy -->|"JSON Lines bind mount"| logs["Host logs/proxy.log"]
    subgraph lab["Docker bridge network lab"]
        client1["client1"] -->|"HTTP and SSH via proxy"| proxy["proxy:8080 and :2222<br/>HTTP: per-IP admission → routing → Round Robin<br/>alpha.test · beta.test"]
        client2["client2"] -->|"HTTP and TCP checks"| proxy
        client2 -->|"Direct lab login"| ssh["ssh-server:22"]
        proxy <-->|"TCP 2222 to SSH 22"| ssh
        proxy <-->|"alpha.test and balanced rotation"| frontend1["frontend1:3000"]
        proxy <-->|"beta.test and balanced rotation"| frontend2["frontend2:3000"]
        proxy <-->|"alpha.test /health and /echo"| backend["backend:3000"]
        frontend1 -->|"GET /health"| backend
        frontend2 -->|"GET /health"| backend
    end
```

## Project structure

```text
cmd/proxy/             Proxy entry point, configuration startup, and signal handling
cmd/demo-http/         Shared frontend and backend entry point
internal/config/       Configuration schema, validation, and unit tests
internal/httpmsg/      HTTP/1.1 parser, encoders, streaming framing, and unit tests
internal/router/       Host, method, and path matching for configured groups
internal/loadbalancer/ Round Robin state per upstream group
internal/ratelimit/    Shared per-IP fixed-window admission
internal/proxy/        Listener lifecycle, HTTP and TCP relays, and raw socket tests
internal/logger/       Concurrent JSON Lines file logger and correlation IDs
config/proxy.json      Lab configuration
docker/                Proxy, demo HTTP, client, and SSH server Dockerfiles
docker-compose.yml     Seven-service topology
.gitattributes         LF line endings for text files
go.mod                 Go 1.24 module
```

## Proxy configuration

The proxy reads `config/proxy.json` when run from the project root. Use
`-config PATH` to select a different file. Compose mounts the lab file read-only
at `/etc/reverse-proxy.json`. After editing it, recreate the proxy with
`docker compose up -d --no-build --force-recreate --no-deps proxy`. If you change
a listener port in the lab, update the corresponding container port mapping.

| JSON field | Meaning | Default or lab value |
| --- | --- | --- |
| `http_listen_addr` | HTTP TCP bind address | Defaults to `:8080` |
| `tcp_listen_addr` | TCP/SSH bind address | Defaults to `:2222` |
| `upstream_groups` | Required object mapping group names to nonempty lists of `host:port` destinations | See the lab routes below |
| `routes` | Required list of rules with `host`, `path_prefix`, `upstream`, and optional `methods` | See the lab routes below |
| `load_balancing_policy` | Destination selection policy for all groups | Defaults to `round_robin`, the only accepted policy |
| `rate_limit.max_requests` | Fixed-window request cap per client IP | Defaults to `100` |
| `rate_limit.window_seconds` | Fixed-window length in seconds | Defaults to `60` |
| `ssh_upstream` | Required TCP/SSH forwarding destination | `ssh-server:22` in the lab |
| `logging.file_path` | Persistent JSON Lines file | Defaults to `logs/proxy.log` |
| `timeouts.header_read_seconds` | Downstream request-header read budget | Defaults to `5` |
| `timeouts.body_read_seconds` | Downstream request-body read budget | Defaults to `30` |
| `timeouts.upstream_connect_seconds` | Upstream DNS and TCP connection budget for HTTP and SSH | Defaults to `3` |
| `timeouts.upstream_io_seconds` | Budget for each upstream I/O phase | Defaults to `30` |
| `timeouts.downstream_write_seconds` | Downstream response write budget | Defaults to `30` |

Listener addresses may omit the host to bind to all interfaces. Upstream
addresses require a hostname or IP address and a port. Use brackets around
IPv6 literals in addresses with ports. Ports must be between 1 and 65535.
Configuration validation checks address syntax without resolving DNS and
requires positive rate-limit settings.

### Lab routes

The router loads these rules from JSON. A match returns the configured upstream
group and its destinations. The Round Robin selector chooses the next
destination in that group.

| Host | Path prefix | Methods | Upstream group | Destinations |
| --- | --- | --- | --- | --- |
| `alpha.test` | `/` | Any | `frontend1` | `frontend1:3000` |
| `beta.test` | `/` | Any | `frontend2` | `frontend2:3000` |
| `alpha.test` | `/health` | GET | `backend` | `backend:3000` |
| `alpha.test` | `/echo` | POST | `backend` | `backend:3000` |
| `alpha.test` | `/balanced` | Any | `balanced` | `frontend1:3000`, `frontend2:3000` |

The router compares hostnames case-insensitively after removing an optional
port and trailing DNS dot. It matches the escaped path without the query and
preserves the original request target for encoding. A prefix matches the exact
path or a path underneath it on a segment boundary. For example, `/echo`
matches `/echo` and `/echo/items`, while `/echoes` falls through to another
eligible rule. The root prefix `/` covers all origin-form paths. A prefix
ending with `/` already ends at a segment boundary.

The longest prefix among eligible host, path, and method matches wins. An
omitted or empty methods list allows all methods, and method names are
case-sensitive. Startup validation rejects rules with the same normalized host
and path prefix when their permitted methods overlap.

## Round Robin and fixed-window admission

The proxy builds one Round Robin selector at startup from
`upstream_groups` and `load_balancing_policy`. Each group has its own next
index, protected by a mutex. Selection starts at index zero, advances in the
configured order, and wraps after the last destination. Routes that name the
same group share its index. The selection lock is released before dialing.

With a fresh proxy, four requests to `alpha.test/balanced` return
Frontend 1, Frontend 2, Frontend 1, and Frontend 2 in order. A group with a
single destination always selects that destination. Each admitted matching
request gets one dial attempt to its selected destination. A failed
destination consumes the turn and returns `502`. Automatic failover and
retries are outside this milestone.

One shared fixed-window limiter tracks counts by TCP peer IP across all HTTP
routes. It ignores the source port and all forwarded identity headers. IPv4
and IPv4-mapped IPv6 use the same key. Native IPv6 addresses use their
normalized binary form. The TCP/SSH listener bypasses HTTP admission.

Windows begin when the limiter is initialized and advance by whole configured
window durations. Inside one lock, the next request at or after a boundary
replaces the old counters and checks the new quota. Rejected requests leave
the count at its cap. Requests with malformed or unsupported headers are
rejected before admission. An admitted request counts even if routing,
body parsing, or forwarding later fails.

After quota exhaustion, the proxy returns an empty `429 Too Many Requests`
with `Content-Length: 0` and `Connection: close`. `Retry-After` is the number of
seconds remaining until the next boundary, rounded up. Rejection happens
before route lookup or backend selection. Connection cleanup discards at
most 32 KiB for up to 250 ms, so the proxy can return `429` without waiting
for the rejected upload.

## Receiver lifecycle

The proxy opens both listeners before accepting connections. If the second
bind fails, startup closes the first listener and reports the bind error.
Each listener has its own accept loop, and every accepted connection gets its
own goroutine and the handler for that listener. The receiver tracks active
connections and closes each connection when its handler returns.

Ctrl+C or SIGTERM cancels the startup context. The receiver closes both
listeners, waits for the accept loops to exit, then closes the active sockets
so blocked handlers can return. Established upstream sockets also close on
cancellation. The receiver waits for handlers before exiting. An unexpected
accept error triggers the same cleanup and is returned to the entry point.

## Persistent logs and correlation

The proxy opens its log before binding either listener. The logger serializes
synchronous append writes under one mutex. The receiver waits for HTTP and
TCP handlers to finish their final records on shutdown, then the proxy closes
the file. An open failure prevents startup. Write failures are reported to
stderr while the proxy continues serving traffic.

Omitting `logging` or `logging.file_path` selects `logs/proxy.log`. An empty or
whitespace-only path is invalid. The path is relative to the process’s working
directory unless it is absolute. From the repository root, the local file is
`logs/proxy.log`. Compose runs the proxy from `/` and mounts the host's
`./logs` directory at `/logs`, so the container writes
`/logs/proxy.log` and PowerShell can read `.\logs\proxy.log`. The bind mount
preserves the file across container recreation. The proxy creates missing
parent directories. Generated logs are excluded from Git and Docker build
contexts.

Each line is a separate JSON object with a UTC timestamp, an `INFO`, `WARN`,
or `ERROR` level, and an event name. HTTP uses an internally generated
`request_id`. Raw TCP uses an internally generated `connection_id`. Related
events keep the same ID. The proxy records the TCP peer IP and leaves
forwarding headers as defined by the encoders.

| Lifecycle | Events |
| --- | --- |
| HTTP | `http_request_received`, `http_route_selected`, `http_response_ready`, `http_error`, `http_request_completed` |
| TCP and SSH | `tcp_connection_accepted`, `tcp_upstream_dial`, `tcp_upstream_connected`, `tcp_upstream_failed`, `tcp_forward_failed`, `tcp_connection_completed` |
| Proxy | `proxy_started`, `proxy_start_failed`, `proxy_listener_failed`, `proxy_stopped` |

For HTTP, the receive record contains the method, original Host, and parsed
path with the query removed. The route record includes the matched host and
prefix, group, policy, and selected destination. A request rejected by the
rate limiter logs `429` and `retry_after_seconds` before any routing occurs.
The response-ready event is written immediately before the first downstream
write for a final response. The completion record includes the status only
when the complete status line was written. It also reports duration and
outcome. For example, a truncated response may have status `200` and outcome
`failed`. A successful relay has outcome `relayed`, including when the
upstream returns an HTTP error status.

TCP completions report duration, outcome, and byte counts in both directions.
HTTP and TCP failures use stable categories such as `malformed_request`,
`upstream_dial`, and `tcp_forward`, with messages derived from those categories.
The logs exclude raw error input, query
strings, bodies, authorization and cookie headers, and SSH payloads.

The following illustrative records show one successful HTTP request.

```jsonl
{"timestamp":"2026-03-16T10:15:30.001Z","level":"INFO","event":"http_request_received","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/"}
{"timestamp":"2026-03-16T10:15:30.002Z","level":"INFO","event":"http_route_selected","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/","route_host":"alpha.test","path_prefix":"/","upstream_group":"frontend1","balancing_policy":"round_robin","upstream":"frontend1:3000"}
{"timestamp":"2026-03-16T10:15:30.008Z","level":"INFO","event":"http_response_ready","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/","route_host":"alpha.test","path_prefix":"/","upstream_group":"frontend1","balancing_policy":"round_robin","upstream":"frontend1:3000","status":200}
{"timestamp":"2026-03-16T10:15:30.009Z","level":"INFO","event":"http_request_completed","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/","route_host":"alpha.test","path_prefix":"/","upstream_group":"frontend1","balancing_policy":"round_robin","upstream":"frontend1:3000","status":200,"outcome":"relayed","duration_ms":8}
```

## Raw TCP and SSH forwarding

The TCP listener accepts a client socket and opens one upstream TCP connection
using `ssh_upstream` from the validated JSON configuration. The lab uses
`ssh-server:22`. The existing `timeouts.upstream_connect_seconds` applies
while dialing. An established session stays open until both streams finish, a
socket error occurs, or the proxy shuts down.

Each session runs two independent `io.Copy` operations. On normal EOF, the
proxy half-closes the destination's write side so the peer sees EOF in that
direction. The reverse stream can still send data. A copy error or receiver
cancellation closes both sockets to release blocked reads and writes. The
handler waits for both copies to finish before returning. If dialing fails,
the receiver closes the client socket silently.

This path streams opaque bytes, including encrypted SSH traffic. Host keys,
authentication, and encryption stay between the SSH client and server. The
TCP listener operates independently of HTTP parsing, routing, header
rewriting, Round Robin, rate limiting, and HTTP request deadlines. Separate
sessions can run alongside each other and alongside HTTP requests.

## HTTP forwarding and response relay

1. The receiver parses one client request head and validates its framing and
   connection options. Requests with `Expect` receive `417`.
2. The fixed-window limiter either admits the TCP peer or returns `429`.
3. The router matches the group. Round Robin selects one destination, and the
   forwarder dials it using `net.Dialer.DialContext`.
4. The request encoder writes the rewritten head and streams the request body
   directly from the client to the upstream socket. The proxy uses bounded
   buffers for transfer, and the request body has a single reader.
5. The response parser uses the original request method to interpret upstream
   framing. It skips up to eight informational responses. A protocol switch
   (`101`) or a ninth informational response produces `502`.
6. The response encoder relays the final status, end-to-end headers, and body.
   It writes bodyless responses without reading a body. Close-delimited
   responses end when the upstream closes and the proxy closes downstream.

Each exchange uses one client connection and one new upstream TCP connection
with `Connection: close`. Shutdown cancels active dials and closes established
upstream connections as well as clients. Request encoding finishes before the
proxy reads the upstream response. Automatic retries and connection reuse are
outside this milestone.

Header parsing and client body reading get separate deadlines. Connecting to
the upstream uses the dial timeout. Writing the request, reading the final
response head, and streaming the response body each get a fresh upstream I/O
deadline. The downstream write deadline starts when relay begins. These
deadlines apply to complete phases.

An unmatched route returns `404` after the proxy checks its framed request
body. Malformed or incomplete client requests receive `400` when possible,
and a client read timeout receives `408`. Upstream DNS, dial, write, and
response errors before downstream output produce `502 Bad Gateway`.
After a downstream write has begun, a failed response stream closes the client
socket and logs a short diagnostic without request or header data.

## Raw HTTP/1.1 parser

`internal/httpmsg` separates message types, request and response parsing, shared
header syntax, body framing, and chunk decoding. `ReadRequest` returns the
method, original target, escaped path and query, version, Host, and headers.
`ReadResponse` returns the version, status code, reason phrase, and headers.
It takes the original request method to determine whether a body is allowed.
Both return a `BodyFraming` value and an `io.Reader` over the same
`bufio.Reader`. Read the body to EOF before parsing the next message.
An error during parsing or body reading ends use of that stream.
[RFC 9112 message format and framing](https://www.rfc-editor.org/rfc/rfc9112.html#section-6.3)

Headers preserve field order, repeated fields, capitalization, and the bytes
after each colon. `Headers.Values(name)` matches the name case-insensitively
and returns one value per field with surrounding spaces and tabs removed.

| Framing | Body reader behavior |
| --- | --- |
| `BodyNone` | Returns EOF without advancing the stream. Used for unframed requests and responses to HEAD, 1xx, 204, and 304. |
| `BodyContentLength` | Reads the declared number of bytes and reports premature EOF. Numerically identical repeated lengths are accepted. |
| `BodyChunked` | Streams decoded bytes, validates chunk extensions and delimiters, and consumes the final chunk and trailers. |
| `BodyCloseDelimited` | Streams an otherwise unframed response until the peer closes the connection. |

Chunk extensions and trailers are consumed and discarded. Trailer fields never
change framing or appear in the initial header list. A message with both
`Transfer-Encoding` and `Content-Length`, conflicting lengths, or a transfer
coding other than a single `chunked` is rejected. Limits include 8 KiB for
the start line, 8 KiB per header line, 32 KiB for the initial header section,
4 KiB per chunk-size line, and 8 KiB for trailers. The limits include CRLF
delimiters.

The parser accepts CRLF-terminated HTTP/1.1 messages and origin-form request
targets. It requires a single Host with a DNS-style name, IPv4 address, or
bracketed IPv6 address and an optional port. It rejects obsolete folded fields,
space before a field-name colon, other request-target forms, CONNECT tunnels,
and upgrade requests. A `101` response is parsed as bodyless and leaves any
upgraded protocol bytes unread. HTTP/1.0, HTTP/2, and HTTP/3 are outside this
milestone.

The receiver closes each HTTP connection after one response. It uses
`timeouts.header_read_seconds` for header reads and
`timeouts.body_read_seconds` for client body streaming. It returns `400` for malformed messages,
`408` for read timeouts, `414` for excessive start lines, `431` for excessive
headers or trailers, `417` for `Expect` fields including `100-continue`,
`429` for exhausted quotas, `501` for unsupported HTTP features, `404` when no
route matches, and `505` for unsupported HTTP versions.

### Raw request examples

The wire uses CRLF line endings and an empty line after the last header.

```http
GET /files/a%2Fb?sort=asc HTTP/1.1
Host: alpha.test:8080
X-Tag: blue
x-tag: green

```

The parser returns method `GET`, target `/files/a%2Fb?sort=asc`, path
`/files/a%2Fb`, query `sort=asc`, version `HTTP/1.1`, Host
`alpha.test:8080`, and `BodyNone`. Looking up `X-Tag` returns separate
`blue` and `green` values.

```http
POST /echo HTTP/1.1
Host: alpha.test
Content-Length: 5

hello
```

This request exposes `BodyContentLength` with length 5 and streams exactly the
five bytes of `hello`.

## HTTP/1.1 encoding

`httpmsg.WriteRequest` writes to an `io.Writer` using the selected upstream
address and the original client connection's `RemoteAddr()`. It preserves
the method, HTTP version, and escaped request target, including the query.
It uses the selected upstream for `Host`, the peer's IP without its port for
`X-Forwarded-For`, the original Host for `X-Forwarded-Host`, and `http` for
`X-Forwarded-Proto`. An IPv6 zone identifies a local interface and is omitted
from the outgoing Host.

Both encoders parse the options in every `Connection` field, reject invalid
option tokens, and remove nominated fields and the incoming `Connection`.
Known connection-specific fields such as `Keep-Alive`, `Proxy-Connection`,
`TE`, `Trailer`, `Upgrade`, `Proxy-Authorization`, and
`Proxy-Authenticate` are also removed. End-to-end fields keep their values
and order, including separate `Set-Cookie` fields. The encoders append
`Via: 1.1 cn-reverse-proxy` and generate `Connection: close` for requests and
final responses. [RFC 9110 §7.6.1 and §7.6.3](https://www.rfc-editor.org/rfc/rfc9110.html#section-7.6.1)

The request encoder discards incoming `Forwarded` and all `X-Forwarded-*`
fields. It also removes peer-address aliases such as `X-Real-IP`,
`X-Original-Forwarded-For`, `Client-IP`, `True-Client-IP`, and
`CF-Connecting-IP`. Only the TCP peer supplies the forwarded client IP.

For example, the encoder receives this request from TCP peer `192.0.2.42`.

```http
GET /files/a%2Fb?sort=asc HTTP/1.1
Host: alpha.test:8080
Connection: keep-alive, X-Lab-Hop
X-Lab-Hop: temporary
X-Forwarded-For: 192.0.2.9
X-Request-ID: lab-42

```

With `frontend1:3000` supplied as the selected address, the encoder writes the following request.

```http
GET /files/a%2Fb?sort=asc HTTP/1.1
X-Request-ID: lab-42
Host: frontend1:3000
X-Forwarded-For: 192.0.2.42
X-Forwarded-Host: alpha.test:8080
X-Forwarded-Proto: http
Via: 1.1 cn-reverse-proxy
Connection: close

```

`httpmsg.WriteResponse` also takes the original request method. It preserves
the response status and reason phrase. HEAD and 304 responses can retain a
validated representation length as metadata, while informational and 204
responses omit length and transfer-coding fields. The encoder rejects 101
protocol switches and successful CONNECT tunnels.

### Streaming body framing

The encoders regenerate the outgoing framing fields from parsed metadata.
A fixed-length message writes one `Content-Length` and copies exactly that
many bytes. For a chunked message, the encoder writes new chunks from the
decoded stream using a bounded buffer. It writes the terminal zero chunk
only after successful EOF. Incoming extensions and trailers are discarded.
Close-delimited responses stream to EOF with no length or transfer-coding
field. The caller owns the connection and closes it after a final response
or an encoding error. Bodyless responses never read the body reader.
[RFC 9112 message framing](https://www.rfc-editor.org/rfc/rfc9112.html#section-6.3)

## Verify the lab

Run from the repository root in PowerShell. Tests use in-memory streams and
ephemeral loopback listeners. Initial Alpine image builds need access to the
Alpine package repositories.

```powershell
go build ./...
go test ./...
docker compose config
docker compose up -d --build
docker compose ps
curl.exe -fsS -H "Host: alpha.test" http://127.0.0.1:18080/
curl.exe -fsS -H "Host: beta.test" http://127.0.0.1:18080/
curl.exe -fsS -H "Host: alpha.test" http://127.0.0.1:18080/health
```

The two root requests should show different frontends, and the health check
should print `ok`.

### Verify persistent logs

After building and starting the services above, run these commands in
PowerShell. Expect `200 OK`, `404 Not Found`, and `502 Bad Gateway`,
respectively. The last Docker command restores Frontend 1.

```powershell
docker compose exec -T client1 curl -i http://alpha.test:8080/
docker compose exec -T client1 curl -i http://proxy:8080/ -H "Host: unknown.test"
docker compose stop frontend1
docker compose exec -T client1 curl -i http://alpha.test:8080/
docker compose start frontend1
```

The following SSH command should print the server hostname and close the
connection, leaving a correlated TCP completion with byte counts. Enter the
lab password `reverse-proxy-lab` when prompted.

```powershell
docker compose exec client1 ssh -o StrictHostKeyChecking=accept-new -p 2222 labuser@proxy hostname
```

Inspect the same append-only file from inside and outside the container.

```powershell
docker compose exec -T proxy cat /logs/proxy.log
Get-Content .\logs\proxy.log -Tail 30
```

Read and filter JSON Lines by one successful HTTP request ID. Keep the same
PowerShell session for the recreation check.

```powershell
$records = Get-Content .\logs\proxy.log | ForEach-Object { $_ | ConvertFrom-Json }
$id = ($records | Where-Object { $_.event -eq 'http_request_completed' -and $_.status -eq 200 } | Select-Object -Last 1).request_id
$records | Where-Object { $_.request_id -eq $id } | Format-Table timestamp, event, status, outcome

docker compose up -d --no-build --force-recreate --no-deps proxy
docker compose exec -T client1 curl -i http://alpha.test:8080/
$recordsAfter = Get-Content .\logs\proxy.log | ForEach-Object { $_ | ConvertFrom-Json }
$recordsAfter | Where-Object { $_.request_id -eq $id } | Format-Table timestamp, event, status, outcome
Get-Content .\logs\proxy.log -Tail 10
```

Expect the original four lifecycle records for `$id` to remain in the file
and the new request to append records under a different ID.

### Verify Round Robin

On a fresh proxy, run four requests to the balanced route from PowerShell.

```powershell
1..4 | ForEach-Object {
    docker compose exec -T client1 curl -fsS http://alpha.test:8080/balanced | Select-String '<h1>'
}
```

Expect Frontend 1, Frontend 2, Frontend 1, and Frontend 2 in order.

### Verify the per-IP quota

In `config/proxy.json`, temporarily set `rate_limit.max_requests` to `3` and
keep `rate_limit.window_seconds` at `60`. Recreate only the proxy and issue
the requests within its first window.

```powershell
docker compose up -d --no-build --force-recreate --no-deps proxy
1..4 | ForEach-Object {
    docker compose exec -T client1 curl -sS -i http://alpha.test:8080/balanced
}
docker compose exec -T client2 curl -sS -i http://alpha.test:8080/balanced
```

Client 1 gets three `200 OK` responses followed by `429 Too Many Requests`
with `Retry-After`. Client 2 still gets `200 OK` and Frontend 2 because the
rejected request left the next destination in place. Once the advertised
retry period has elapsed, client 1 can send successful requests again.

Restore `rate_limit.max_requests` to `100` and keep
`rate_limit.window_seconds` at `60`, then recreate the proxy with
`docker compose up -d --no-build --force-recreate --no-deps proxy`.

### Verify binary echo

Open a client container shell with `docker compose exec client1 sh` and run
the following. A successful `cmp` prints nothing.

```sh
printf 'first line\r\n\000second line\377\n' > /tmp/echo.in
curl -fsS --data-binary @/tmp/echo.in http://alpha.test:8080/echo -o /tmp/echo.out && cmp /tmp/echo.in /tmp/echo.out
exit
```

### Verify header rewriting with `GET /inspect`

Both demo frontends return a JSON object with `host`, `connection`, `x_test`,
`x_forwarded_for`, `x_forwarded_host`, `x_forwarded_proto`, and `via`. This is
a local lab endpoint and reports only those fields.

```powershell
docker compose exec client1 curl -sS -i http://frontend1:3000/inspect
docker compose exec client1 curl -sS -i -H "Connection: X-Test" -H "X-Test: request" -H "X-Forwarded-For: 192.0.2.1" http://alpha.test:8080/inspect
```

The direct response contains `Connection: X-Test`, `X-Test: response`, and
`X-End-To-End: preserved`. When the proxy sends `Connection: close`, the demo
adds `close` to its response's nomination so Go's HTTP server preserves it
on the wire. The proxied response retains `X-End-To-End: preserved` and omits
`X-Test`. Its JSON should contain `host: frontend1:3000`, `connection: close`,
an empty `x_test`, the client's Docker IP in `x_forwarded_for`,
`x_forwarded_host: alpha.test:8080`, `x_forwarded_proto: http`, and a proxy
entry in `via`.

### Verify error responses

```powershell
curl.exe -i -H "Host: unknown.test" http://127.0.0.1:18080/
curl.exe -i -H "Host:" http://127.0.0.1:18080/
curl.exe -i -H "Host: alpha.test" -H "Expect: 100-continue" --data-binary "hello" http://127.0.0.1:18080/echo
docker compose stop backend
curl.exe -i -H "Host: alpha.test" http://127.0.0.1:18080/health
docker compose start backend
```

Expect `404`, `400`, `417`, and `502` in order. The last command restores the
backend.

### Verify SSH forwarding

The lab username is `labuser` and the lab-only password is `reverse-proxy-lab`.
Run the following in PowerShell. Enter the lab password at the SSH prompt.

```powershell
docker compose exec -T ssh-server hostname
docker compose exec client1 ssh -o StrictHostKeyChecking=accept-new -p 2222 labuser@proxy hostname
```

The two commands should print the same hostname.

Open an interactive session from PowerShell.

```powershell
docker compose exec client1 ssh -o StrictHostKeyChecking=accept-new -p 2222 labuser@proxy
```

Inside the SSH session, run the following. Expect the server hostname and
`labuser`.

```sh
hostname
whoami
```

Keep the SSH session open and run this command in another PowerShell terminal.

```powershell
docker compose exec -T client2 curl -i http://beta.test:8080/
```

Expect `200 OK` and the Frontend 2 page. Run `whoami` again in the existing SSH
session to confirm it stayed connected. Run `exit` there when finished.

### Verify the TCP listener and shutdown

```powershell
docker compose exec client1 curl -fsS http://frontend1:3000/backend/health
docker compose exec client2 curl -fsS http://frontend2:3000/backend/health
Test-NetConnection -ComputerName 127.0.0.1 -Port 12222
docker compose stop proxy
docker compose ps -a proxy
docker compose start proxy
```

The frontend health checks should print `ok`, the TCP probe should connect,
and the stopped proxy should show exit code 0 after receiving SIGTERM. If you
leave a proxied SSH session open during the stop, that session should close.

Stop and remove the lab containers with `docker compose down`.
