# CN Reverse Proxy

Computer Networks Course Project - Phase 1

A socket-based reverse proxy written in Go for a Docker Compose lab. Phase 1
will add HTTP routing, load balancing, rate limiting, TCP/SSH forwarding, and
logging.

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
- The HTTP handler still returns a fixed `501 Not Implemented` response. The
  TCP/SSH handler returns immediately, which closes the connection.

### Planned for later milestones

- HTTP parsing and encoding, host-based routing, upstream forwarding, and
  response relay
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
| `timeouts.header_read_seconds` | HTTP header-read timeout in seconds. The placeholder uses it as its socket deadline. | Defaults to `5` |
| `timeouts.upstream_connect_seconds` | Planned upstream connection timeout in seconds | Defaults to `3` |

Listener addresses may omit the host to bind to all interfaces. Upstream
addresses require a hostname or IP address and a port. Use brackets around
IPv6 literals in addresses with ports. Ports must be between 1 and 65535.
Configuration validation checks address syntax without resolving DNS. To
prepare the final rate-limit demonstration, set `rate_limit.max_requests` to
`3` and keep `rate_limit.window_seconds` at `60`.

### Lab routes for the next milestone

These settings are validated at startup and will take effect once the router and
forwarder are implemented.

| Host | Path prefix | Methods | Upstream group | Destinations |
| --- | --- | --- | --- | --- |
| `alpha.test` | `/` | Any | `frontend1` | `frontend1:3000` |
| `beta.test` | `/` | Any | `frontend2` | `frontend2:3000` |
| `alpha.test` | `/health` | GET | `backend` | `backend:3000` |
| `alpha.test` | `/echo` | POST | `backend` | `backend:3000` |
| `alpha.test` | `/balanced` | Any | `balanced` | `frontend1:3000`, `frontend2:3000` |

The next milestone should match the request hostname case-insensitively after
removing its optional port and trailing DNS dot. Match the path without its
query string. A prefix matches the exact path or a path underneath it on a
segment boundary. For example, `/echo` matches `/echo` and `/echo/items`, while
`/echoes` falls through to another matching rule. The root prefix `/` covers
all paths. A prefix ending with `/` already ends at a segment boundary.

Among the rules that match the host, path, and method, use the longest path
prefix. An omitted or empty methods list allows all methods. Method names are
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
