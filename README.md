# CN Reverse Proxy

A university Computer Networks project that implements an HTTP/1.1 reverse proxy
and a raw TCP relay for SSH in Go 1.24. The proxy uses the standard library and
raw sockets. The frontend and backend demo services use Go's HTTP server.

The [final verification runbook](docs/final-verification.md) contains the nine
official runtime scenarios, requirements traceability, and the report and video
plans. The owner completed the final Windows and Go 1.24 Alpine checks and all
nine automated runtime scenarios on the implementation archived at `dc975be`:
**9 PASS, 0 FAIL, 0 NOT RUN (Overall PASS)**. The final run restored the original
HTTP/TCP listener ports, the 100-request/60-second quota, and all seven services.
Actual evidence is recorded in the runbook; the report includes correlated logs.

## Start the lab

Use Docker Desktop with Linux containers from the repository root in PowerShell.
Install Go 1.24 to run the Windows build and tests locally. The initial image
builds need the Go and Alpine base images and access to Alpine's package registry
for curl and OpenSSH.

```powershell
docker compose config --quiet
docker compose up -d --build
docker compose ps
docker compose exec -T client1 curl -i http://alpha.test:8080/
```

Expect seven running services and a `200 OK` response containing Frontend 1.
The stable lab endpoints on the Windows host are `http://127.0.0.1:18080` and TCP
`127.0.0.1:12222`. HTTP routing uses the requested Host, so a host-side curl
request can supply `-H "Host: alpha.test"`.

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

Only the proxy publishes host ports. Windows loopback port `18080` maps to HTTP
port `8080`, and `12222` maps to TCP port `2222`. Both aliases resolve to the proxy
inside the shared `lab` bridge network.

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
docs/                  Final runbook, traceability, report, and video plan
scripts/verify.ps1     Runtime verification and presentation scenarios
```

## Proxy configuration

The proxy reads `config/proxy.json` by default. Use `-config PATH` to select a
different file. Compose mounts the lab file read-only at
`/etc/reverse-proxy.json`. Recreate the proxy after a configuration edit with
`docker compose up -d --no-build --force-recreate --no-deps proxy`. Update the
container-side port mapping only when the changed listener needs host access.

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

## HTTP forwarding

1. The receiver parses one HTTP/1.1 request, validates its framing, and applies
   the per-IP quota.
2. The router selects the longest eligible path prefix. Round Robin selects
   one destination from the matched group, in configured order. One mutex per
   group protects its cursor. Routes sharing a group share that cursor. A failed
   dial consumes its turn and returns `502`.
3. The encoder streams the request to the selected upstream over a fresh TCP
   connection. It preserves the original escaped target and query, rewrites
   Host, regenerates forwarding headers from the TCP peer and original Host,
   appends Via, and emits `Connection: close`.
4. The proxy parses the upstream response and streams its final status, headers
   and body downstream. In both directions it removes the incoming Connection
   field, its nominated headers, and standard hop-by-hop fields. The encoder
   rebuilds framing and preserves repeated end-to-end headers. Upstream failure
   before transmission can return `502`. An interrupted response after
   transmission begins ends the connection.

The parser accepts fixed-length and chunked bodies, bodyless responses, and
close-delimited upstream responses. It rejects conflicting lengths or mixed
Transfer-Encoding and Content-Length and enforces start-line, header, chunk-line,
and trailer limits. Chunk extensions and trailers are consumed and discarded.
Each HTTP phase has its configured deadline.

The fixed window starts when the proxy initializes. Admission uses only the
normalized TCP peer IP across routes. It ignores source ports and client-provided
forwarding headers. The default allows **100 requests per 60 seconds**. The first
request at or after a boundary resets the counters. Rejected requests receive
`429` and a rounded-up `Retry-After` in seconds before routing or selection.
Requests with malformed or unsupported headers are rejected before admission.
An admitted request counts even if routing, body parsing, or forwarding later fails.

## TCP and SSH forwarding

The TCP listener dials `ssh_upstream` and copies bytes in both directions
concurrently. EOF in one direction half-closes the destination write side and
allows the reverse stream to finish. Socket errors or shutdown close both ends.
The HTTP limiter and HTTP deadlines apply only to the HTTP listener. The
upstream connect timeout applies to SSH dialing, and established sessions can
stay open. SSH authentication and encryption remain between the client and server.

For the local lab, use username `labuser` and password `reverse-proxy-lab`.

```powershell
docker compose exec client1 ssh -o StrictHostKeyChecking=accept-new -p 2222 labuser@proxy
```

## Logging and shutdown

The proxy opens the file before binding its listeners. A mutex serializes JSON
Lines writes. Request and TCP connection IDs are generated internally. HTTP
events capture reception, route selection, response readiness and completion.
TCP completion records include outcome and byte counts in both directions.
Completion events keep the committed status when a partial response fails.
Logs store client IP, Host, and escaped path, and exclude query strings,
credential headers, cookie values, request and response bodies, and SSH payloads.

Omitting `logging` or `logging.file_path` defaults to `logs/proxy.log` relative
to the proxy's working directory. Empty or whitespace-only paths are rejected.
Compose works from `/` and binds `./logs` to `/logs`, so the proxy's
`/logs/proxy.log` is the host's `.\logs\proxy.log`. The file survives proxy
recreation. Startup fails if the log cannot be opened, and write failures are
reported to stderr.

On Ctrl+C or SIGTERM, the proxy cancels its context, closes its listeners and
active sockets, waits for connection handlers, and closes the log. If the second
listener fails to bind, startup closes the first listener and the log.

These JSON Lines records illustrate one request. They are examples.

```jsonl
{"timestamp":"2026-03-16T10:15:30.001Z","level":"INFO","event":"http_request_received","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/"}
{"timestamp":"2026-03-16T10:15:30.002Z","level":"INFO","event":"http_route_selected","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/","route_host":"alpha.test","path_prefix":"/","upstream_group":"frontend1","balancing_policy":"round_robin","upstream":"frontend1:3000"}
{"timestamp":"2026-03-16T10:15:30.008Z","level":"INFO","event":"http_response_ready","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/","route_host":"alpha.test","path_prefix":"/","upstream_group":"frontend1","balancing_policy":"round_robin","upstream":"frontend1:3000","status":200}
{"timestamp":"2026-03-16T10:15:30.009Z","level":"INFO","event":"http_request_completed","request_id":"KQ3TW2SHV4GTBJC63ZKNQGYDZE","protocol":"http","client_ip":"172.18.0.4","method":"GET","host":"alpha.test:8080","path":"/","route_host":"alpha.test","path_prefix":"/","upstream_group":"frontend1","balancing_policy":"round_robin","upstream":"frontend1:3000","status":200,"outcome":"relayed","duration_ms":8}
```

## Test and verify

```powershell
go build ./...
go test -count=1 -v ./...
go vet ./...
```

With the lab images already built, run the nine runtime checks in Windows PowerShell 5.1.

```powershell
.\scripts\verify.ps1 -Mode Verify
.\scripts\verify.ps1 -Mode Demo -Transcript
.\scripts\verify.ps1 -Scenario 2
```

Verify mode runs unattended. Demo mode pauses between scenarios. Scenario 6
waits for the configured 60-second window, and scenario 7 uses the documented
lab credential with OpenSSH askpass. `-Transcript` saves a separate file under
ignored `logs/`. The script reports live evidence and exits nonzero on failure.
It restores the original configuration after temporary changes and leaves the
seven-service lab running. Use the [final verification runbook](docs/final-verification.md)
for prerequisites, recovery steps, the original manual commands, and the Go
1.24 Alpine checks. When finished with the lab, stop it with `docker compose down`.

## Known limitations

- The HTTP path accepts origin-form HTTP/1.1 requests and handles one request per
  client connection. TLS termination, other HTTP versions, CONNECT, upgrades,
  and upstream connection reuse are outside the lab scope. `Expect` requests
  receive `417`.
- Round Robin is the sole supported policy. Each request gets one upstream dial
  attempt. A route prefix matches escaped path bytes as received.
- A close-delimited response uses connection closure as its boundary. A client
  cannot infer the intended length from that framing alone. The demo echo
  application buffers its input. The proxy streams it.
- Log storage is append-only. Retention and rotation are outside the lab scope.
