# CN Reverse Proxy

Computer Networks Course Project - Phase 1

A socket-based reverse proxy written in Go for a Docker Compose lab. Phase 1
will add HTTP routing, load balancing, rate limiting, TCP/SSH forwarding, and
logging.

## Status

### Milestone 1 complete in the project files

- Docker Compose defines seven services on one bridge network. Docker DNS
  resolves service names inside the network. The aliases `alpha.test` and
  `beta.test` both resolve to `proxy` inside the network.
- The proxy reads its listener addresses from JSON and opens both listeners
  with Go's `net.Listen`. The HTTP listener sends a fixed `501 Not Implemented`
  response. The TCP/SSH listener accepts and closes connections. Both behaviors
  are temporary placeholders.
- The frontends serve different HTML pages and can each reach the backend's
  health endpoint. The backend returns the original request bytes from
  `POST /echo`.
- The SSH server creates its host keys at startup and allows a non-root lab user
  to log in. Test it directly from either client container.

### Planned for later milestones

- HTTP parsing and encoding, host-based routing, and upstream forwarding
- Load balancing, rate limiting, and request logging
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
cmd/proxy/         Proxy entry point
cmd/demo-http/     Shared frontend and backend entry point
internal/config/   Proxy JSON configuration loader
internal/proxy/    Raw TCP listeners and temporary connection handlers
config/proxy.json  Listener addresses
docker/            Proxy, demo HTTP, client, and SSH server Dockerfiles
docker-compose.yml Seven-service topology
go.mod             Go 1.24 module
```

The proxy reads `config/proxy.json` when run from the project root. Compose mounts
the same file read-only at `/etc/reverse-proxy.json`. To apply an edit in Docker,
recreate the proxy container with `docker compose up -d --force-recreate --no-deps proxy`.
If you change the listener ports, update the matching container ports in Compose.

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
