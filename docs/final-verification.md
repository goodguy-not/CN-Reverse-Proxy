# Final verification

Milestone 9 records the final source review and lab verification. The original
university Phase 1 specification was subsequently supplied and compared against
the source archive for commit `dc975be`. The rubric has 13 criteria totaling
300 points. The verification results below are observed results, not assigned grades.

- **Static review:** The source and configuration cover the 13 official criteria.
- **Automated checks:** The owner's final Windows and Go 1.24 Alpine tests passed.
  All 81 top-level Go test functions in 19 files match PASS entries in the
  supplied output; no FAIL or SKIP entries were observed. Build, vet, Compose
  validation, and the proxy dependency check (no `net/http`) passed.
- **Runtime verification:** On 2026-12-25 UTC (2026-12-26 Tehran), the owner ran
  `scripts/verify.ps1 -Mode Verify -Transcript`: **9 PASS, 0 FAIL, 0 NOT RUN;
  Overall PASS**. Transcript: `verification-20261226-000918-1f89aaa0.txt`
  (local ignored logs directory). Final cleanup restored HTTP :8080,
  TCP :2222, quota 100/60s and all seven running services.

## Official rubric traceability

| Criterion | Points | Main implementation | Observed scenario |
| --- | ---: | --- | --- |
| Topology | 5 | `docker-compose.yml`, network `lab`, seven services | 1 |
| Docker | 10 | `docker/*.Dockerfile`, Go 1.24 builds | 1 |
| Routing | 5 | `internal/router/router.go` | 2 |
| Configuration | 10 | `config/proxy.json`, `internal/config/` | 1, 6 |
| Receiver | 30 | `internal/proxy/listeners.go` | 1, 7 |
| Parser | 40 | `internal/httpmsg/request.go`, `response.go`, framing files | 3 |
| Encoder | 30 | `internal/httpmsg/encode.go`, `sanitize.go` | 3, 4 |
| Load Balancer | 20 | `internal/loadbalancer/round_robin.go` | 5 |
| Rate Limiter | 20 | `internal/ratelimit/fixed_window.go` | 6 |
| Forwarder | 30 | `internal/proxy/forward.go` | 3, 8 |
| Response Relay | 50 | `internal/proxy/forward.go`, response encoder | 3, 8 |
| SSH | 40 | `internal/proxy/tcp_forward.go` | 7 |
| Logger | 10 | `internal/logger/logger.go`, `internal/proxy/http_trace.go` | 9 |
| **Total** | **300** | | |

## Final runtime results

| Scenario | Result | Duration (s) |
| --- | --- | ---: |
| 1. Configuration and port rebinding | PASS | 4.4 |
| 2. Domain, path, and method routing | PASS | 2.0 |
| 3. Binary HTTP forwarding | PASS | 0.3 |
| 4. HTTP header filtering | PASS | 1.0 |
| 5. Round-robin balancing | PASS | 2.3 |
| 6. Fixed-window rate limiting | PASS | 63.2 |
| 7. SSH with concurrent HTTP | PASS | 1.1 |
| 8. Upstream failure isolation | PASS | 4.8 |
| 9. Log correlation and persistence | PASS | 1.9 |

The nine scenario durations sum to 81.0 seconds; this is demonstration time,
not a performance benchmark. Scenario 6 deliberately waits for the real window.

## Supplemental implementation traceability

| Review item | Implementation found by static inspection | Automated coverage | Runtime evidence and limits |
| --- | --- | --- | --- |
| 1. Build and topology | [Compose](../docker-compose.yml), [Dockerfiles](../docker/), and [go.mod](../go.mod) define seven services on the `lab` bridge. Only the proxy publishes loopback ports. Its aliases, read-only config, and writable log mount are present. Both Go image builds use Go 1.24 Alpine. | Build, vet, Alpine test suite, and Compose validation below. | Scenario 1 checks startup, Docker DNS, host access, rebinding, and image reuse. Base images and the Alpine package registry are prerequisites on a fresh machine. |
| 2. Startup configuration | [main.go](../cmd/proxy/main.go), [config.Load](../internal/config/config.go), [validation](../internal/config/validation.go), and [proxy.json](../config/proxy.json) apply defaults and validate settings before startup. Listeners, groups, routes, policy, quota, timeouts, SSH target, and log file are configurable. | `TestLoadValidConfig`, `TestLoadConfigOverrides`, `TestLoadLoggingFilePath`, `TestLoadRejectsInvalidConfig`, `TestLoadRouteAmbiguity`. | Scenarios 1 and 6 exercise the mounted config. The shipped quota remains 100 requests per 60 seconds. Round Robin is the sole supported policy. |
| 3. Receiver and shutdown | [listeners.go](../internal/proxy/listeners.go) uses separate accept loops and tracked connection workers. Startup unwinds an earlier bind on failure. Cancellation closes listeners and active sockets and waits for handlers. | `TestOpenListenersFailure`, `TestReceiverDispatchesToEachHandler`, `TestReceiverHandlesClientsConcurrently`, `TestReceiverCancellationClosesListenersAndClients`. | Scenarios 1 and 7 exercise listeners and concurrent traffic. Scenario 7 includes an optional active-session shutdown check. |
| 4. Raw HTTP parsing and framing | [request.go](../internal/httpmsg/request.go), [response.go](../internal/httpmsg/response.go), [headers.go](../internal/httpmsg/headers.go), [body.go](../internal/httpmsg/body.go), and [chunked.go](../internal/httpmsg/chunked.go) parse bounded heads, enforce Host and framing rules, and expose body readers. | `TestReadRequestRejectsInvalidInput`, `TestRequestHeadLimits`, `TestRejectsInvalidFramingHeaders`, `TestReadChunkedBodyRejectsInvalidInput`, `TestReadBodylessResponseLeavesNextMessage`. | Scenarios 2–3 exercise the deployed HTTP/1.1 path. Unsupported modes are listed in the README. |
| 5. HTTP serialization and message boundaries | [encode.go](../internal/httpmsg/encode.go) and [encode_body.go](../internal/httpmsg/encode_body.go) serialize heads and rebuild fixed-length or chunked framing. EOF handling respects framing and the original request method. | `TestWriteRequestReencodesChunkedBody`, `TestWriteResponseStreamingFraming`, `TestWriteBodylessResponse`, `TestWriteFixedLengthDoesNotConsumeExtraBytes`, `TestWriteResponseBodyErrorsAndWriterErrors`. | Scenario 3 checks framing and exact payload bytes. Existing socket fixtures cover close-delimited, chunked, and bodyless upstream responses. |
| 6. Host, path, and method routing | [router.Match](../internal/router/router.go) normalizes Host and chooses the longest eligible escaped path prefix with segment boundaries. The encoder forwards the original target. [Validation](../internal/config/validation.go) checks competing routes. | `TestMatchConfiguredRoutes`, `TestLoadRouteAmbiguity`, `TestHTTPLogLifecycleUsesInternalIDAndSafeFields`. | Scenario 2 distinguishes actual upstream choices, method fallback, and proxy-generated 404. |
| 7. Header handling | [sanitizeHeaders](../internal/httpmsg/sanitize.go) removes Connection nominees and standard hop-by-hop fields in both directions. [Encoders](../internal/httpmsg/encode.go) preserve repeated end-to-end fields, generate Host and forwarding headers, append Via, and rebuild framing. | `TestWriteRequestRewritesHeadersAndRoundTripsBinaryBody`, `TestWriteResponseRoundTripsFixedLengthAndRepeatedCookies`, `TestForwardGETRewritesBothHeaderSetsAndSelectsFirstDestination`, `TestInspectResponseNominatesTestHeaderOnClose`. | Scenario 4 compares the direct and proxied inspection endpoint. |
| 8. Streaming and upstream errors | [forward](../internal/proxy/forward.go) dials raw TCP, streams both messages, enforces phase deadlines, and returns 502 for eligible failures before transmission. An interrupted transmission closes without writing a second response. | `TestForwardBinaryPOST`, `TestForwardStreamsRequestBeforeUploadCompletes`, `TestForwardConcurrentClients`, `TestForwardUpstreamResponseTimeout`, `TestForwardIncompleteUpstreamBodyClosesDownstream`. | Scenarios 3 and 8 verify deployment. Close-delimited framing alone cannot distinguish a shortened response from a normal closing boundary. The demo echo buffers input. The proxy streams it. |
| 9. Round Robin | [Balancer.Next](../internal/loadbalancer/round_robin.go) serializes and wraps each group's cursor. [Request handling](../internal/proxy/handlers.go) admits before routing and selects once before dialing. | `TestRoundRobinConcurrentSelections`, `TestRoundRobinGroupIsolation`, `TestReceiverBalancesRequestsAndSharesGroupAcrossRoutes`, `TestForwardUnavailableUpstreamWithoutFallback`. | Scenario 5 starts with a fresh rotation. Scenario 6 checks that rejection leaves the next turn available. A failed dial consumes its turn. |
| 10. Fixed-window admission | [Limiter.Allow](../internal/ratelimit/fixed_window.go) uses the normalized TCP peer IP with one shared quota across routes. It resets counts on the anchored window and rounds Retry-After up. [handlers.go](../internal/proxy/handlers.go) returns 429 before selection. | `TestFixedWindowConcurrentQuota`, `TestFixedWindowPeerIPNormalization`, `TestFixedWindowQuotaAndRetryAfter`, `TestReceiverQuotaUsesTheTCPPeerAndSharesAcrossRoutes`, `TestReceiverQuotaRejectsBeforeDialOrRotationAndResets`. | Scenario 6 covers two Docker peers and reset. The two-peer Go fixture may skip if the OS has neither a second IPv4 loopback address nor IPv6 loopback. |
| 11. Raw TCP and SSH | [tcp_forward.go](../internal/proxy/tcp_forward.go) dials the configured endpoint, copies in both directions, propagates half-closes, and closes sockets on cancellation. HTTP parsing and admission run on the other listener. | `TestTCPForwarderPreservesBinaryInBothDirections`, both half-close tests, `TestTCPForwarderUnavailableUpstreamClosesSilently`, `TestTCPForwarderShutdownClosesBothEndpoints`, `TestReceiverForwardsHTTPWhileTCPIsActive`. | Scenario 7 exercises OpenSSH and concurrent HTTP. |
| 12. Persistent logging and correlation | [logger.go](../internal/logger/logger.go), [http_trace.go](../internal/proxy/http_trace.go), and [tcp_forward.go](../internal/proxy/tcp_forward.go) produce append-only UTC JSON Lines with random IDs, outcomes, and TCP counts. [listeners.go](../internal/proxy/listeners.go) closes the file after handlers exit. [.gitignore](../.gitignore) and [.dockerignore](../.dockerignore) exclude runtime logs. | `TestConcurrentLoggingAndIdentifierGeneration`, `TestOpenAppendsAcrossReinitialization`, `TestHTTPLogCorrelatesLocalErrorOutcomes`, `TestHTTPLogIncompleteResponseKeepsCommittedStatusAndFailedOutcome`, `TestTCPLogLifecycleAndByteCounts`, `TestRunFlushesConnectionCompletionBeforeClosingLog`. | Scenario 9 checks the actual bind mount, log ordering, statuses, and persistence. Log retention is manual. Confirm the Git index has no runtime logs using the checklist below. |
| 13. Delivery and reproducibility | The [README](../README.md) records architecture, configuration, commands, credentials, and limits. This runbook separates review from runtime evidence and provides nine demonstrations. | Complete suite and toolchain checks passed in the owner-supplied output. | All nine scenarios passed in the saved transcript; official rubric comparison is provided above. |

**Framing review.** For the supported path, the parser rejects conflicting lengths
and combined length and transfer-coding headers. It bounds header reads, enforces
one Host, and validates chunk boundaries. Outbound messages get framing from the
parsed body model instead of copying incoming framing fields. The receiver
handles one request per client connection and dials a separate upstream connection
for that request. These are source findings for the lab topology. Final socket
and Docker behavior was verified in the nine automated runtime scenarios.

**Review correction.** [The unavailable-upstream fixture](../internal/proxy/forward_errors_test.go)
now reserves its ephemeral port until the backup and proxy listeners have bound.
This prevents those listeners from reusing the port intended to be unavailable.
The 502, no-fallback, rotation, and quota assertions are preserved.

## Initial automated checklist

Run in Windows PowerShell from the repository root with Go 1.24 and Docker
Desktop in Linux-container mode. Use the existing `golang:1.24-alpine` image for
the container test.

```powershell
$goFiles = @(Get-ChildItem -Path .\cmd,.\internal -Recurse -File -Filter '*.go' | ForEach-Object { $_.FullName })
gofmt -w $goFiles
go build ./...
go test -count=1 -v ./...
go vet ./...

$repoRoot = (Get-Location).Path
docker run --rm --pull=never --mount "type=bind,source=$repoRoot,target=/src,readonly" -w /src golang:1.24-alpine go test -count=1 -v ./...

docker compose config --quiet
docker compose up -d --build
docker compose ps --all
git ls-files -- logs '*.log'
```

Expect zero exit codes, test package summaries with no failures, seven running
services, and empty output from the Git index check. Record test skips separately.
The Alpine command mounts source read-only and writes test data to container
temporary storage. Initial Docker builds can require access to Alpine's registry.

**Result** Passed per the project owner.

## Automated runtime scenarios

Use Windows PowerShell 5.1 and Docker Desktop in Linux-container mode. Complete
the image build in the checklist above once. The script starts or reuses the
seven services from the existing images. Allow it to control this lab during
the run and leave other client traffic idle so the order, quotas, and log
evidence are attributable to the checks.

```powershell
.\scripts\verify.ps1 -Mode Verify
.\scripts\verify.ps1 -Mode Demo
.\scripts\verify.ps1 -Scenario 2
.\scripts\verify.ps1 -Mode Demo -Transcript
```

Verify runs all nine scenarios without pauses. Demo runs the same assertions
and waits for Enter between scenarios so you can explain the observed behavior.
`-Scenario` selects any one scenario from 1 to 9. Scenario 6 displays the wait
for the real fixed window. Scenario 7 uses the existing Alpine OpenSSH client
with a temporary askpass helper and isolated known-hosts file. It supplies the
documented lab credential without a password prompt or terminal output. If SSH
authentication fails, the script reports failure. Use the manual scenario 7 below
to retry interactively.

Each scenario prints commands, observations, assertions, and elapsed time. The
summary shows PASS, FAIL, and NOT RUN. The script exits with status 1 if any
required check fails. Optional error and TCP examples in scenario 9 come from
the current run, so they may be absent when running that scenario on its own.
Add `-Transcript` to write `logs/verification-<timestamp>-<suffix>.txt`.
The runtime directory is ignored and `logs/proxy.log` holds the proxy JSON records.

Scenarios 1 and 6 back up the mounted JSON under a unique temporary path. Cleanup
copies back the original bytes, verifies their SHA-256 hash, and recreates the
proxy from the existing image. Scenario 8 restarts Frontend 1 in cleanup. If
restoration fails, the script reports failure and skips remaining scenarios.
If a forced interruption prevents cleanup, use `Restore-LabConfig` below with
the printed backup path. If Frontend 1 was stopped, run
`docker compose start frontend1`. A completed run checks HTTP port 8080, SSH
port 2222, the 100-request quota per 60 seconds, and all seven running services.

**Script runtime result** Overall PASS: 9 PASS, 0 FAIL, 0 NOT RUN in the observed final run.

## Manual runbook setup

Run scenarios in order from the repository root. Start the lab with the checklist
above and keep unrelated client traffic idle during rotation, rate-limiting,
and correlation checks. Capture actual output before marking a scenario PASS or FAIL.

Paste the following helpers into PowerShell. Each backup is an exact copy
outside the repository and has its own filename. Keep its printed path until
restoration is confirmed. The helpers write UTF-8 without a BOM.

```powershell
$LabConfig = (Resolve-Path .\config\proxy.json).Path

function Backup-LabConfig {
    $backup = Join-Path ([System.IO.Path]::GetTempPath()) ("cn-proxy-" + [guid]::NewGuid().ToString("N") + ".json")
    [System.IO.File]::Copy($LabConfig, $backup)
    $backup
}

function Write-LabConfig($Config) {
    $json = $Config | ConvertTo-Json -Depth 20
    [System.IO.File]::WriteAllText($LabConfig, $json + [Environment]::NewLine, [System.Text.UTF8Encoding]::new($false))
}

function Restart-LabProxy {
    docker compose up -d --no-build --force-recreate --no-deps proxy
    if ($LASTEXITCODE -ne 0) { throw 'Proxy recreation failed.' }
    for ($i = 0; $i -lt 20; $i++) {
        $startup = docker compose logs --no-color proxy
        if ($LASTEXITCODE -eq 0 -and ($startup -match 'HTTP listening on')) { return }
        Start-Sleep -Milliseconds 500
    }
    throw 'Proxy did not report an HTTP listener.'
}

function Restore-LabConfig([string]$Backup) {
    [System.IO.File]::Copy($Backup, $LabConfig, $true)
    Restart-LabProxy
}

function Read-LabLog {
    Get-Content -LiteralPath .\logs\proxy.log -Encoding UTF8 |
        ForEach-Object { $_ | ConvertFrom-Json -ErrorAction Stop }
}
```

If a terminal closes before cleanup, open a new PowerShell terminal, load the
helpers, and run `Restore-LabConfig 'THE_PRINTED_BACKUP_PATH'`. The original
backup remains available if a recreation fails.

## 1. Startup and listener port change without a rebuild

**Purpose** Verify seven-service startup, default HTTP access, and internal
listener rebinding from the mounted config.

**Preconditions** The full lab is running with `http_listen_addr` set to `:8080`
and `8081` available inside the proxy container.

```powershell
docker compose ps --all
curl.exe -fsS -H 'Host: alpha.test' http://127.0.0.1:18080/
docker compose exec -T client1 curl -fsS http://alpha.test:8080/

$beforeImage = docker inspect --format '{{.Image}}' (docker compose ps -q proxy)
if ($LASTEXITCODE -ne 0 -or -not $beforeImage) { throw 'Could not identify the original proxy image.' }
$portBackup = Backup-LabConfig
Write-Host "Original port configuration saved at $portBackup"

try {
    $cfg = Get-Content -Raw -LiteralPath $LabConfig | ConvertFrom-Json
    $cfg.http_listen_addr = ':8081'
    Write-LabConfig $cfg
    Restart-LabProxy

    $afterImage = docker inspect --format '{{.Image}}' (docker compose ps -q proxy)
    if ($LASTEXITCODE -ne 0 -or $beforeImage -ne $afterImage) { throw 'Proxy image changed.' }
    "Proxy image before: $beforeImage"
    "Proxy image after:  $afterImage"

    docker compose exec -T client1 curl -fsS http://alpha.test:8081/
    if ($LASTEXITCODE -ne 0) { throw 'The new internal port failed.' }

    docker compose exec -T client1 curl -sS --connect-timeout 2 --max-time 3 http://alpha.test:8080/
    if ($LASTEXITCODE -ne 7) { throw 'Expected a connection failure on the old internal port.' }
} finally {
    Restore-LabConfig $portBackup
}

docker compose exec -T client1 curl -fsS http://alpha.test:8080/
curl.exe -fsS -H 'Host: alpha.test' http://127.0.0.1:18080/
```

**PASS** Seven services run. Frontend 1 is reachable at the default ports,
then at internal port 8081 during the change. Port 8080 refuses the internal
connection during that change. The image IDs match. Both default checks work
after restoration. Any missing condition is a FAIL.

**Cleanup** The `finally` block restores the original JSON and recreates the
proxy. The temporary test uses the internal Docker network because the existing
host mapping still targets container port 8080.

**Result** Manual run passed per the project owner.

## 2. Domain, path, and method routing

**Purpose** Show domain routing, path routing, method-specific fallback, and an
unmatched host.

**Preconditions** Restore the normal configuration and run the three HTTP
upstreams.

```powershell
docker compose exec -T client1 curl -i http://alpha.test:8080/
docker compose exec -T client1 curl -i http://beta.test:8080/
docker compose exec -T client1 curl -i http://alpha.test:8080/health
docker compose exec -T client1 curl -i http://alpha.test:8080/echo
docker compose exec -T client1 curl -i --data-binary 'route-check' http://alpha.test:8080/echo
docker compose exec -T client1 curl -i -H 'Host: unknown.test' http://proxy:8080/

Read-LabLog | Where-Object { $_.event -eq 'http_route_selected' -and $_.path -eq '/echo' } |
    Select-Object -Last 2 | Format-Table method, path, upstream_group, upstream
```

**PASS** The two root requests return `200` with Frontend 1 and Frontend 2,
respectively. Alpha `/health` returns `200` and `ok` from `backend`. GET
`/echo` falls back to Frontend 1, which returns `404` for that path. POST
`/echo` returns `200` and `route-check` from `backend`. The latest two
`/echo` route records show the distinct groups. The unknown host returns a
proxy `404`. A different result is a FAIL.

**Cleanup** No configuration or service changes.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## 3. Binary POST and exact body comparison

**Purpose** Verify the POST echo route, framing, and binary fidelity.

**Preconditions** The backend and `client1` are running with the default quota.

Open the Alpine shell from PowerShell.

```powershell
docker compose exec client1 sh
```

Run inside that shell.

```sh
input=$(mktemp)
output=$(mktemp)
headers=$(mktemp)
trap 'rm -f "$input" "$output" "$headers"' EXIT

printf 'first line\r\n\000second line\377\n' > "$input"
curl -fsS -D "$headers" -o "$output" --data-binary @"$input" http://alpha.test:8080/echo || exit 1
cat "$headers"
printf 'Input size in bytes: '
wc -c < "$input"
cmp "$input" "$output" || exit 1
printf 'Binary bodies match.\n'
exit
```

**PASS** The status is `200 OK`, `Content-Type` is `application/octet-stream`,
and `Content-Length` matches the input size. A chunked response would need
valid chunked framing and the same decoded bytes. `cmp` succeeds and the shell
prints `Binary bodies match.`. A curl error, framing mismatch, or different
bytes is a FAIL.

**Cleanup** The shell trap removes the three temporary files on exit.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## 4. Hop-by-hop filtering and forwarded metadata

**Purpose** Check request and response filtering with the inspection endpoint,
plus Host and forwarding metadata.

**Preconditions** Frontend 1 and `client1` are running on the lab network.

```powershell
$clientContainer = docker compose ps -q client1
docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $clientContainer
docker compose exec -T client1 curl -i http://frontend1:3000/inspect
docker compose exec -T client1 curl -i -H 'Connection: X-Test' -H 'X-Test: request' -H 'X-Forwarded-For: 192.0.2.1' http://alpha.test:8080/inspect
```

**PASS** The direct response has `Connection: X-Test`, `X-Test: response`,
and `X-End-To-End: preserved`. The proxied response contains
`X-End-To-End: preserved` and the proxy's Via, and omits the upstream
`X-Test`. Its JSON has an empty `x_test`, `host` equal to `frontend1:3000`,
`connection` equal to `close`, `x_forwarded_for` equal to the inspected
container IP, `x_forwarded_host` equal to `alpha.test:8080`,
`x_forwarded_proto` equal to `http`, and `via` containing
`1.1 cn-reverse-proxy`. A missing end-to-end field or unexpected forwarded
value is a FAIL.

**Cleanup** No configuration or service changes.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## 5. Round-robin rotation

**Purpose** Verify the ordered rotation of the `balanced` group.

**Preconditions** Both frontends are running. The proxy uses the normal quota.
Keep other traffic to `/balanced` idle during the check.

```powershell
Restart-LabProxy
1..4 | ForEach-Object {
    docker compose exec -T client1 curl -fsS http://alpha.test:8080/balanced | Select-String '<h1>'
    if ($LASTEXITCODE -ne 0) { throw 'Balanced request failed.' }
}
```

**PASS** The headings are Frontend 1, Frontend 2, Frontend 1, Frontend 2, in
that order. Any missing or out-of-order heading is a FAIL.

**Cleanup** Recreation resets the in-memory counters and leaves the shipped
configuration in place.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## 6. Fixed window, independent clients, and reset

**Purpose** Verify a three-request limit, Retry-After, independent peer IPs,
and admission after the original window.

**Preconditions** Both clients and frontends are running. Start at the normal
100/60 settings and keep other requests from these clients idle.

```powershell
$quotaBackup = Backup-LabConfig
Write-Host "Original quota configuration saved at $quotaBackup"

try {
    $cfg = Get-Content -Raw -LiteralPath $LabConfig | ConvertFrom-Json
    $cfg.rate_limit.max_requests = 3
    $cfg.rate_limit.window_seconds = 60
    Write-LabConfig $cfg
    $windowProbe = [Diagnostics.Stopwatch]::StartNew()
    Restart-LabProxy

    $four = @(1..4 | ForEach-Object {
        docker compose exec -T client1 curl -sS -D - -o /dev/null -w '%{http_code}\n' http://alpha.test:8080/balanced
        if ($LASTEXITCODE -ne 0) { throw 'Could not obtain an HTTP status from client1.' }
    })
    $four
    $codes = @($four | Where-Object { $_ -match '^[1-5][0-9][0-9]$' })
    if (($codes -join ',') -ne '200,200,200,429') { throw 'Unexpected client1 status sequence.' }

    $retryLine = $four | Select-String '^Retry-After:\s+([0-9]+)\s*$' | Select-Object -Last 1
    if (-not $retryLine) { throw 'The 429 had no numeric Retry-After.' }
    $retry = [int]$retryLine.Matches[0].Groups[1].Value
    if ($retry -lt 1 -or $retry -gt 60) { throw 'Retry-After is outside the configured window.' }

    $client2 = @(docker compose exec -T client2 curl -sS -w '%{http_code}\n' http://alpha.test:8080/balanced)
    if ($LASTEXITCODE -ne 0 -or $client2[-1] -ne '200' -or -not ($client2 -match '<h1>Frontend 2</h1>')) {
        throw 'Client2 did not receive the next round-robin destination.'
    }
    if ($windowProbe.Elapsed.TotalSeconds -ge 60) { throw 'Repeat the check with both clients in the initial window.' }
    $client2

    Start-Sleep -Seconds $retry
    $resetCode = docker compose exec -T client1 curl -sS -o /dev/null -w '%{http_code}\n' http://alpha.test:8080/balanced
    if ($LASTEXITCODE -ne 0 -or $resetCode -ne '200') { throw 'Client1 was not admitted after the boundary.' }
    "Client1 status after reset: $resetCode"
} finally {
    Restore-LabConfig $quotaBackup
}

(Get-Content -Raw -LiteralPath $LabConfig | ConvertFrom-Json).rate_limit
```

**PASS** Client 1 returns `200, 200, 200, 429` within the initial window. The
429 includes a positive Retry-After. Client 2 gets `200` and Frontend 2 before
the wait, confirming the rejection left that turn available. Client 1 gets
`200` after the wait. The restored settings show `100` and `60`. Any failed
assertion is a FAIL.

**Cleanup** The `finally` block restores the original JSON and recreates the
proxy without rebuilding.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## 7. Simultaneous SSH and HTTP

**Purpose** Demonstrate real SSH through the raw TCP listener while HTTP stays
available.

**Preconditions** `ssh-server`, both clients, the proxy and Frontend 2 are
running with the normal config. Have two PowerShell terminals at the repo root.

In the first terminal, obtain the server hostname and start the proxied session.

```powershell
docker compose exec -T ssh-server hostname
docker compose exec client1 ssh -o StrictHostKeyChecking=accept-new -p 2222 labuser@proxy
```

Enter lab password `reverse-proxy-lab` when prompted. Inside SSH run the following.

```sh
hostname
whoami
```

Leave SSH open. In the second PowerShell terminal run the following.

```powershell
docker compose exec -T client2 curl -i http://beta.test:8080/
```

Return to the first terminal and run `whoami` and `exit` in the same SSH session.

**PASS** The hostnames match and both `whoami` calls print `labuser`. The HTTP
response is `200 OK` with Frontend 2, and the original SSH session stays usable
until exit. A mismatch or disconnection is a FAIL.

**Cleanup** Exit SSH. As an optional separate shutdown check, open another SSH
session and run `docker compose stop proxy` from the second terminal. Expect
the SSH connection to close and `docker compose ps --all proxy` to show the
proxy exited with code 0. Restore with `Restart-LabProxy`.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## 8. Upstream failure isolation

**Purpose** Verify Frontend 1 failure returns 502 while Frontend 2 continues
serving, then verify recovery.

**Preconditions** Both frontends are running and the default quota is restored.

```powershell
try {
    docker compose stop frontend1
    if ($LASTEXITCODE -ne 0) { throw 'Frontend 1 did not stop.' }
    docker compose exec -T client1 curl -i http://alpha.test:8080/
    docker compose exec -T client1 curl -i http://beta.test:8080/
} finally {
    docker compose start frontend1
    if ($LASTEXITCODE -ne 0) { throw 'Frontend 1 could not be restored.' }
}
docker compose exec -T client1 curl -fsS --retry 5 --retry-delay 1 --max-time 10 http://alpha.test:8080/
```

**PASS** Alpha root gives `502 Bad Gateway` while Frontend 1 is stopped. Beta
root still gives `200 OK` with Frontend 2. The final request gives Frontend 1
after restart. A failed healthy route or absent recovery is a FAIL.

**Cleanup** The `finally` block starts Frontend 1 again. The last curl command
allows the service time to resume listening.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## 9. Persistent logs and correlation

**Purpose** Verify one correlated HTTP lifecycle, error and TCP records, and
persistence across recreation without rebuilding.

**Preconditions** Run scenarios 2, 6, 7, and 8 first for representative 404, 429,
502, and SSH records. Restore the default configuration, confirm Frontend 1 is
available, and keep unrelated traffic to the same route idle.

```powershell
function Wait-LabAlphaCompletion([int]$AfterCount) {
    for ($i = 0; $i -lt 20; $i++) {
        $record = Read-LabLog | Select-Object -Skip $AfterCount |
            Where-Object { $_.event -eq 'http_request_completed' -and $_.host -eq 'alpha.test:8080' -and $_.path -eq '/' } |
            Select-Object -Last 1
        if ($record) { return $record }
        Start-Sleep -Milliseconds 250
    }
    throw 'No new alpha request completion found.'
}

$beforeCount = @(Read-LabLog).Count
docker compose exec -T client1 curl -i http://alpha.test:8080/
$current = Wait-LabAlphaCompletion $beforeCount
$currentId = $current.request_id

Read-LabLog | Where-Object { $_.request_id -eq $currentId } |
    Format-Table timestamp, event, upstream, status, outcome

foreach ($code in 404,429,502) {
    Read-LabLog | Where-Object { $_.event -eq 'http_error' -and $_.status -eq $code } |
        Select-Object -Last 1 | Format-Table request_id, status, category, retry_after_seconds
}
Read-LabLog | Where-Object { $_.event -eq 'tcp_connection_completed' -and $_.outcome -eq 'completed' } |
    Select-Object -Last 1 | Format-List connection_id, upstream, outcome, bytes_client_to_upstream, bytes_upstream_to_client

docker compose exec -T proxy cat /logs/proxy.log
Get-Content .\logs\proxy.log -Tail 30

Restart-LabProxy
$afterRestartCount = @(Read-LabLog).Count
docker compose exec -T client1 curl -i http://alpha.test:8080/
$new = Wait-LabAlphaCompletion $afterRestartCount
Read-LabLog | Where-Object { $_.request_id -in $currentId,$new.request_id } |
    Format-Table request_id, event, status, outcome
```

**PASS** The first response is `200`. Its ID links exactly these four ordered
events: `http_request_received`, `http_route_selected`, `http_response_ready`,
and `http_request_completed`. The ready and completed statuses match the
response. Relevant error categories appear for 404, 429, and 502, and a TCP
completion has a connection ID and counts for both directions. After recreation,
the original ID still has all four records and the new request appends a different
ID with status 200. Missing or uncorrelated evidence is a FAIL.

**Cleanup** The lab remains running and the log remains on the host. When all
evidence is collected, `docker compose down` removes the containers while
leaving the host log.

**Result** PASS in the corresponding automated final scenario; separate manual repetition is optional.

## Suggested project report outline

1. **Purpose and requirements.** State the course problem, lab scope, and which
   rubric wording can be verified from the original specification.
2. **Architecture and topology.** Draw the seven-service network, host mappings,
   request path, TCP path, and persistent log mount.
3. **Implementation.** Describe configuration and receiver lifecycle, raw HTTP
   framing and encoders, routing and header rules, streaming, round robin,
   fixed-window admission, TCP half-close, and correlated logs. Cite the source
   files and functions in the traceability table.
4. **Deployment and operation.** Document Go 1.24, Compose, the route table,
   logging paths, timeout behavior, and the temporary configuration restore procedure.
5. **Verification and evidence.** Record the Windows and Alpine test summaries,
   nine scenario outcomes, relevant sanitized log excerpts, and any skips or
   failures. Add evidence after performing the checks.
6. **Limitations and conclusion.** Discuss HTTP/1.1 scope, one-request sockets,
   close-delimited framing, and lab-only constraints. Summarize the observed results.

## Suggested video sequence

Plan for 14 minutes 45 seconds. Build images and verify the lab before recording
so build time stays outside the demonstration. During scenario 6, keep the quota
wait visible or use it to explain the observed Retry-After.

| Video time | Segment |
| --- | --- |
| 0:00–0:45 | Introduce the topology and show the actual Windows and Alpine test summaries. |
| 0:45–2:20 | Scenario 1. Show seven services, port change, identical image IDs, and restoration. |
| 2:20–3:35 | Scenario 2. Show domain, path, method, and unknown-host outcomes. |
| 3:35–4:35 | Scenario 3. Show echo status, framing, and binary comparison. |
| 4:35–5:45 | Scenario 4. Compare direct and proxied inspection and forwarding fields. |
| 5:45–6:35 | Scenario 5. Show four balanced requests from a fresh rotation. |
| 6:35–8:55 | Scenario 6. Show 429 and Retry-After, the second client, reset, and restored quota. |
| 8:55–10:25 | Scenario 7. Show SSH identity, concurrent HTTP, and the same live SSH session. |
| 10:25–11:45 | Scenario 8. Show failure, isolation, and frontend recovery. |
| 11:45–14:15 | Scenario 9. Correlate an HTTP request, show error and TCP records, and show persistence. |
| 14:15–14:45 | Summarize actual results and lab limitations. |
