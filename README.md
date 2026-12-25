# CN Reverse Proxy

Computer Networks Course Project - Phase 1

A socket-based reverse proxy written in Go for a Docker Compose lab. Phase 1
includes HTTP parsing, routing, and encoding. Forwarding, load balancing,
rate limiting, TCP/SSH tunneling, and request logging are planned.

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
- The HTTP and TCP/SSH listeners use separate handlers. The TCP/SSH handler
  returns immediately, which closes that connection.

### Milestone 3

- The raw HTTP/1.1 parser handles request and response heads and streams
  bodies from the same buffered reader.
- The HTTP handler parses one request, consumes its framed body, and returns
  specific HTTP errors for invalid or unsupported input.

### Milestone 4

- The receiver uses the configured routes and returns `501 Not Implemented`
  for a match or `404 Not Found` when no route applies.
- Request and response encoders rewrite headers and stream framed bodies to a
  caller-provided writer.

### Planned for later milestones

- Upstream connections, request forwarding, and response relay
- Round-robin load balancing, fixed-window rate limiting, and request logging
- TCP forwarding and SSH tunneling

## Services

| Service | Role | Address inside the Docker network |
| --- | --- | --- |
| `proxy` | Raw TCP listeners for HTTP and SSH traffic | `proxy:8080`, `proxy:2222` |
| `client1` | Alpine test client with curl and OpenSSH | `client1` |
| `client2` | Alpine test client with curl and OpenSSH | `client2` |
| `frontend1` | HTML page titled Frontend 1 and `GET /backend/health` | `frontend1:3000` |
| `frontend2` | HTML page titled Frontend 2 and `GET /backend/health` | `frontend2:3000` |
| `backend` | `GET /health` and `POST /echo` | `backend:3000` |
| `ssh-server` | OpenSSH server with a lab account | `ssh-server:22` |

The proxy publishes `127.0.0.1:18080` and `127.0.0.1:12222` on the Windows host.
The SSH server and demo HTTP services are reachable within the Docker network.

```mermaid
flowchart LR
    host["Windows host"] -->|"127.0.0.1 ports 18080 and 12222"| proxy
    subgraph lab["Docker bridge network lab"]
        client1["client1"] -->|"HTTP and TCP checks"| proxy["proxy:8080 and :2222<br/>alpha.test · beta.test"]
        client2["client2"] -->|"HTTP and TCP checks"| proxy
        client2 -->|"Direct lab login"| ssh["ssh-server:22"]
        frontend1["frontend1:3000"] -->|"GET /health"| backend["backend:3000"]
        frontend2["frontend2:3000"] -->|"GET /health"| backend
    end
```

## Project structure

```text
cmd/proxy/          Proxy entry point, configuration startup, and signal handling
cmd/demo-http/      Shared frontend and backend entry point
internal/config/    Configuration schema, validation, and unit tests
internal/httpmsg/   HTTP/1.1 parser, encoders, streaming framing, and unit tests
internal/router/    Host, method, and path matching for configured groups
internal/proxy/     TCP receiver, temporary handlers, and unit tests
config/proxy.json   Lab configuration
docker/             Proxy, demo HTTP, client, and SSH server Dockerfiles
docker-compose.yml  Seven-service topology
.gitattributes      LF line endings for text files
go.mod              Go 1.24 module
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
| `load_balancing_policy` | Policy planned for all groups | Defaults to `round_robin`, the only accepted policy |
| `rate_limit.max_requests` | Planned fixed-window request cap per client IP | Defaults to `100` |
| `rate_limit.window_seconds` | Planned fixed-window length in seconds | Defaults to `60` |
| `ssh_upstream` | Required SSH destination | `ssh-server:22` in the lab |
| `timeouts.header_read_seconds` | HTTP header-read timeout in seconds. Also used for the receiver's body-read deadline. | Defaults to `5` |
| `timeouts.upstream_connect_seconds` | Planned upstream connection timeout in seconds | Defaults to `3` |

Listener addresses may omit the host to bind to all interfaces. Upstream
addresses require a hostname or IP address and a port. Use brackets around
IPv6 literals in addresses with ports. Ports must be between 1 and 65535.
Configuration validation checks address syntax without resolving DNS. To
prepare the final rate-limit demonstration, set `rate_limit.max_requests` to
`3` and keep `rate_limit.window_seconds` at `60`.

### Lab routes

The router loads these rules from JSON. A match returns the configured upstream
group and its destinations. Selecting a destination is part of forwarding.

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

## Receiver lifecycle

The proxy opens both listeners before accepting connections. If the second
bind fails, startup closes the first listener and reports the bind error.
Each listener has its own accept loop, and every accepted connection gets its
own goroutine and the handler for that listener. The receiver tracks active
connections and closes each connection when its handler returns.

Ctrl+C or SIGTERM cancels the startup context. The receiver closes both
listeners, waits for the accept loops to exit, then closes the active sockets
so blocked handlers can return. It waits for the connection goroutines before
exiting. An unexpected accept error triggers the same cleanup and is returned
to the entry point.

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
`timeouts.header_read_seconds` for header reads and gives body streaming a fresh
deadline of the same duration. It returns `400` for malformed messages,
`408` for read timeouts, `414` for excessive start lines, `431` for excessive
headers or trailers, `417` for `Expect` fields including `100-continue`,
`501` for unsupported features or a matching route, `404` when no route matches,
and `505` for unsupported HTTP versions. The response parser is exercised by unit tests
while upstream forwarding is pending.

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

The encoders are ready for a future forwarder. The receiver currently uses the
router to decide between the temporary `501` and `404` responses.

## Verify Milestone 4

Run the unit tests from the repository root in PowerShell. The encoder tests
parse messages back from in-memory writers. Receiver tests use ephemeral
loopback ports.

```powershell
go test ./...
```

With the lab services running, rebuild only the proxy and verify routing.

```powershell
docker compose config
docker compose up -d --build --no-deps proxy
curl.exe -i -H "Host: ALPHA.TEST:18080" "http://127.0.0.1:18080/health?check=true"
docker compose exec client2 curl -i http://beta.test:8080/
curl.exe -i -H "Host: unknown.test" http://127.0.0.1:18080/
```

Expect `501` for the two configured hosts and `404` for the unknown host.
The unit tests verify the matched groups, including both destinations for
`/balanced`.

## Verify Milestone 3

Run the parser and receiver tests from the repository root in PowerShell.
They use in-memory streams and ephemeral loopback ports.

```powershell
go test ./...
```

With the lab services running, rebuild only the proxy and check the response
statuses.

```powershell
docker compose config
docker compose up -d --build --no-deps proxy
curl.exe -i -H "Host: alpha.test" "http://127.0.0.1:18080/files/a%2Fb?sort=asc"
curl.exe -i -H "Host: alpha.test" --data-binary "hello" http://127.0.0.1:18080/echo
curl.exe -i -H "Host:" http://127.0.0.1:18080/
curl.exe -i -H "Expect: 100-continue" --data-binary "hello" http://127.0.0.1:18080/echo
```

Expect `501` from the valid GET and POST, `400` from the request without
Host, and `417` from the request with `Expect: 100-continue`.

## Verify Milestone 2

Run the standard-library unit tests from the repository root in PowerShell.
They use temporary configuration files and ephemeral loopback ports.

```powershell
go test ./...
```

If the Milestone 1 services are running, rebuild and start just the proxy.
Check its HTTP placeholder, TCP port, and response to a Docker stop signal.

```powershell
docker compose config
docker compose up -d --build --no-deps proxy
docker compose ps
curl.exe -i -H "Host: alpha.test" http://127.0.0.1:18080/
docker compose exec client2 curl -i http://beta.test:8080/
Test-NetConnection -ComputerName 127.0.0.1 -Port 12222
docker compose stop proxy
docker compose ps -a proxy
docker compose start proxy
```

Both HTTP requests should return `501 Not Implemented`. The TCP probe should
connect, and a stopped proxy should show exit code 0 after receiving SIGTERM.

## Verify Milestone 1

Run these commands from the repository root in PowerShell. Building the Alpine
client and SSH images requires access to the Alpine package repositories.

```powershell
go build ./...
docker compose config
docker compose up --build -d
docker compose ps
```

Both alias checks should return `501 Not Implemented`. The frontend checks should
show distinct headings, and the health checks should print `ok`.

```powershell
docker compose exec client1 curl -i http://alpha.test:8080/
docker compose exec client2 curl -i http://beta.test:8080/
docker compose exec client1 curl -fsS http://frontend1:3000/
docker compose exec client2 curl -fsS http://frontend2:3000/
docker compose exec client1 curl -fsS http://frontend1:3000/backend/health
docker compose exec client2 curl -fsS http://frontend2:3000/backend/health
docker compose exec client1 curl -fsS http://backend:3000/health
```

To check the echo response byte for byte, open a client shell with
`docker compose exec client1 sh`, then run the following in that shell.
`cmp` exits successfully without output when the files match.

```sh
printf 'first line\r\n\000second line\377\n' > /tmp/echo.in
curl -fsS --data-binary @/tmp/echo.in http://backend:3000/echo -o /tmp/echo.out && cmp /tmp/echo.in /tmp/echo.out
exit
```

For the direct SSH check, the lab username is `labuser` and the lab-only
password is `reverse-proxy-lab`. Accept the host key on the first connection.
The direct check should print `labuser`. The connection to port `2222` should
close during SSH handshake while TCP forwarding is pending.

```powershell
docker compose exec client2 ssh labuser@ssh-server id -un
docker compose exec client2 ssh -o ConnectTimeout=5 -p 2222 labuser@proxy
```

Stop and remove the lab containers with `docker compose down`.
