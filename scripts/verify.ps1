[CmdletBinding()]
param(
    [ValidateSet('Verify', 'Demo')]
    [string]$Mode = 'Verify',

    [ValidateRange(1, 9)]
    [int]$Scenario,

    [switch]$Transcript
)

$ErrorActionPreference = 'Stop'
$singleScenario = $PSBoundParameters.ContainsKey('Scenario')
$repoRoot = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$configPath = Join-Path $repoRoot 'config\proxy.json'
$logPath = Join-Path $repoRoot 'logs\proxy.log'
$services = @('proxy', 'client1', 'client2', 'frontend1', 'frontend2', 'backend', 'ssh-server')
$script:labUnsafe = $false

function Assert-LabCheck([bool]$Condition, [string]$Message) {
    if (-not $Condition) {
        Write-Host "  FAIL $Message" -ForegroundColor Red
        throw $Message
    }
    Write-Host "  PASS $Message" -ForegroundColor Green
}

function ConvertTo-NativeArgument([AllowEmptyString()][string]$Value) {
    # ProcessStartInfo.Arguments is a string in .NET Framework. Escape quotes
    # and any backslashes adjacent to quotes using Windows argv rules.
    $escaped = [regex]::Replace($Value, '(\\*)"', '$1$1\"')
    $escaped = [regex]::Replace($escaped, '(\\+)$', '$1$1')
    return ('"' + $escaped + '"')
}

function Start-LabDockerProcess([string[]]$Arguments, [string]$Description) {
    if (-not $Description) {
        $shown = foreach ($arg in $Arguments) {
            if ($arg -match '[\s"]' -or $arg -eq '') { ConvertTo-NativeArgument $arg }
            else { $arg }
        }
        $Description = 'docker ' + ($shown -join ' ')
    }
    Write-Host "  > $Description"

    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.FileName = $script:dockerExe
    $info.WorkingDirectory = $repoRoot
    $info.Arguments = (($Arguments | ForEach-Object { ConvertTo-NativeArgument $_ }) -join ' ')
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.RedirectStandardInput = $true
    $info.RedirectStandardOutput = $true
    $info.RedirectStandardError = $true
    $info.StandardOutputEncoding = [Text.Encoding]::UTF8
    $info.StandardErrorEncoding = [Text.Encoding]::UTF8
    return [Diagnostics.Process]::Start($info)
}

function Close-LabDockerProcess([Diagnostics.Process]$Process) {
    try { $Process.StandardInput.Close() } catch { }
    try {
        if (-not $Process.HasExited) {
            $Process.Kill()
            [void]$Process.WaitForExit(2000)
        }
    } catch {
        if (-not $Process.HasExited) {
            Write-Host "  WARNING Docker command cleanup failed: $($_.Exception.Message)" -ForegroundColor Yellow
        }
    } finally {
        $Process.Dispose()
    }
}

function Invoke-LabDocker {
    param(
        [string[]]$Arguments,
        [int]$TimeoutSeconds = 25,
        [string]$InputText,
        [string]$Description
    )

    $process = Start-LabDockerProcess $Arguments $Description
    try {
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        if ($PSBoundParameters.ContainsKey('InputText')) {
            $process.StandardInput.Write(($InputText -replace "`r`n", "`n"))
        }
        $process.StandardInput.Close()
        if (-not $process.WaitForExit($TimeoutSeconds * 1000)) {
            throw "Docker command timed out after $TimeoutSeconds seconds."
        }
        $exitCode = $process.ExitCode
        if (-not $stdout.Wait(3000) -or -not $stderr.Wait(3000)) {
            throw 'Timed out collecting Docker command output.'
        }
        return [pscustomobject]@{
            ExitCode = $exitCode
            Stdout   = $stdout.Result
            Stderr   = $stderr.Result
        }
    } finally {
        Close-LabDockerProcess $process
    }
}

function Confirm-DockerResult($Result, [string]$Operation) {
    if ($Result.Stderr.Trim()) {
        $color = if ($Result.ExitCode -eq 0) { 'Yellow' } else { 'Red' }
        Write-Host $Result.Stderr.TrimEnd() -ForegroundColor $color
    }
    if ($Result.ExitCode -ne 0) {
        if ($Result.Stdout.Trim()) { Write-Host $Result.Stdout.TrimEnd() }
        throw "$Operation exited with code $($Result.ExitCode)."
    }
}

function Get-LabConfig {
    return (Get-Content -LiteralPath $configPath -Raw -Encoding UTF8 | ConvertFrom-Json)
}

function Confirm-LabDefaults {
    $cfg = Get-LabConfig
    Assert-LabCheck ($cfg.http_listen_addr -eq ':8080' -and $cfg.tcp_listen_addr -eq ':2222' -and
        $cfg.rate_limit.max_requests -eq 100 -and $cfg.rate_limit.window_seconds -eq 60) (
        "Lab config HTTP $($cfg.http_listen_addr), TCP $($cfg.tcp_listen_addr), quota $($cfg.rate_limit.max_requests)/$($cfg.rate_limit.window_seconds)s")
}

function Confirm-RunningServices {
    $result = Invoke-LabDocker -Arguments @('compose', 'ps', '--status', 'running', '--services')
    Confirm-DockerResult $result 'Listing running services'
    $running = @(($result.Stdout -split '\r?\n') | ForEach-Object { $_.Trim() } | Where-Object { $_ })
    Assert-LabCheck ((($running | Sort-Object) -join ',') -eq (($services | Sort-Object) -join ',')) (
        "Seven expected services running. Observed: $($running -join ', ')")
}

function Wait-LabProxy([int]$Port) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $listener = 'HTTP listening on [^\r\n]*:' + $Port + '(?:\s|$)'
    $sshListener = 'TCP/SSH listening on [^\r\n]*:2222(?:\s|$)'
    do {
        $result = Invoke-LabDocker -Arguments @('compose', 'logs', '--no-color', '--tail', '25', 'proxy') -TimeoutSeconds 6
        Confirm-DockerResult $result 'Reading proxy startup'
        $lines = ($result.Stdout + "`n" + $result.Stderr) -split '\r?\n'
        $ready = @($lines | Where-Object { $_ -match $listener })
        $sshReady = @($lines | Where-Object { $_ -match $sshListener })
        if ($ready.Count -gt 0 -and $sshReady.Count -gt 0) {
            Write-Host "  $($ready[-1].Trim())"
            Write-Host "  $($sshReady[-1].Trim())"
            return
        }
        Start-Sleep -Milliseconds 500
    } while ($timer.Elapsed.TotalSeconds -lt 12)
    if ($result.Stdout.Trim()) { Write-Host $result.Stdout.TrimEnd() }
    throw "Proxy did not report both HTTP port $Port and SSH port 2222."
}

function Restart-LabProxy([int]$Port = 8080) {
    $result = Invoke-LabDocker -Arguments @('compose', 'up', '-d', '--no-build', '--pull', 'never',
        '--force-recreate', '--no-deps', 'proxy') -TimeoutSeconds 45
    Confirm-DockerResult $result 'Recreating proxy'
    Wait-LabProxy $Port
}

function Use-LabTemporaryConfig([int]$Port, [scriptblock]$Change, [scriptblock]$Exercise) {
    $backup = Join-Path ([IO.Path]::GetTempPath()) ('cn-proxy-verify-' + [guid]::NewGuid().ToString('N') + '.json')
    [IO.File]::Copy($configPath, $backup)
    $originalHash = (Get-FileHash -LiteralPath $backup -Algorithm SHA256).Hash
    Write-Host "  Original config backup $backup"
    try {
        $cfg = Get-LabConfig
        & $Change $cfg
        $json = ($cfg | ConvertTo-Json -Depth 20) + [Environment]::NewLine
        [IO.File]::WriteAllText($configPath, $json, [Text.UTF8Encoding]::new($false))
        $window = [Diagnostics.Stopwatch]::StartNew()
        Restart-LabProxy $Port
        & $Exercise $window
    } finally {
        try {
            [IO.File]::Copy($backup, $configPath, $true)
            Assert-LabCheck ((Get-FileHash -LiteralPath $configPath -Algorithm SHA256).Hash -eq $originalHash) (
                'Original configuration bytes restored.')
            Restart-LabProxy
            Confirm-LabDefaults
        } catch {
            $script:labUnsafe = $true
            Write-Host "  WARNING Restoration could not be verified. Backup retained at $backup" -ForegroundColor Yellow
            throw
        }
        Remove-Item -LiteralPath $backup
    }
}

function Get-ProxyImageID {
    $container = Invoke-LabDocker -Arguments @('compose', 'ps', '-q', 'proxy')
    Confirm-DockerResult $container 'Finding the proxy container'
    if (-not $container.Stdout.Trim()) { throw 'Proxy container ID is missing.' }
    $image = Invoke-LabDocker -Arguments @('inspect', '--format', '{{.Image}}', $container.Stdout.Trim())
    Confirm-DockerResult $image 'Reading the proxy image ID'
    if ($image.Stdout.Trim() -notmatch '^sha256:[0-9a-f]{64}$') {
        throw "Unexpected proxy image ID: $($image.Stdout.Trim())"
    }
    return $image.Stdout.Trim()
}

function Request-LabHttp {
    param([string]$Client, [string]$Url, [string[]]$CurlOptions = @())

    $curl = @('compose', 'exec', '-T', $Client, 'curl', '-sS', '--noproxy', '*',
        '--connect-timeout', '3', '--max-time', '10', '-D', '-', '-w', '\n__CN_STATUS__=%{http_code}\n')
    $result = Invoke-LabDocker -Arguments ($curl + $CurlOptions + @($Url)) -TimeoutSeconds 15
    Confirm-DockerResult $result "HTTP request to $Url"

    $text = $result.Stdout -replace "`r`n", "`n"
    $status = [regex]::Match($text, '\n__CN_STATUS__=([0-9]{3})\n?\z')
    if (-not $status.Success) { throw "curl did not emit a status for $Url." }
    $wire = $text.Substring(0, $status.Index)
    $split = $wire.IndexOf("`n`n", [StringComparison]::Ordinal)
    if ($split -lt 0) { throw "No HTTP response header boundary for $Url." }
    $head = $wire.Substring(0, $split)
    $lines = $head -split "`n"
    $headers = @{}
    foreach ($line in ($lines | Select-Object -Skip 1)) {
        if ($line -match '^([^:]+):[ \t]*(.*)$') {
            $name = $Matches[1]
            $value = $Matches[2].Trim()
            if ($headers.ContainsKey($name)) { $headers[$name] += ', ' + $value }
            else { $headers[$name] = $value }
        }
    }
    Write-Host "  $Client -> $Url  $($lines[0])"
    return [pscustomobject]@{
        Status  = [int]$status.Groups[1].Value
        Head    = $head
        Headers = $headers
        Body    = $wire.Substring($split + 2)
    }
}

function Get-FrontendName($Response) {
    $heading = [regex]::Match($Response.Body, '<h1>\s*([^<]+)\s*</h1>')
    if ($heading.Success) { return $heading.Groups[1].Value.Trim() }
    return ''
}

function Confirm-Frontend($Response, [string]$Expected) {
    $observed = Get-FrontendName $Response
    Assert-LabCheck ($Response.Status -eq 200 -and $observed -eq $Expected) (
        "Expected HTTP 200 / $Expected. Observed $($Response.Status) / '$observed'.")
}

function Open-LabLog {
    $share = [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete
    return [IO.File]::Open($logPath, [IO.FileMode]::Open, [IO.FileAccess]::Read, $share)
}

function Get-LabLogOffset {
    if (-not [IO.File]::Exists($logPath)) { return [long]0 }
    $stream = Open-LabLog
    try {
        $offset = $stream.Length
        # The writer may be appending. Bookmark only a complete line.
        while ($offset -gt 0) {
            $stream.Position = $offset - 1
            if ($stream.ReadByte() -eq 10) { return $offset }
            $offset--
        }
        return [long]0
    } finally {
        $stream.Dispose()
    }
}

function Read-LabLogFrom([long]$Offset) {
    if (-not [IO.File]::Exists($logPath)) {
        if ($Offset -gt 0) { throw 'The previously observed proxy log is missing.' }
        return
    }
    $stream = Open-LabLog
    try {
        if ($stream.Length -lt $Offset) { throw 'The proxy log shrank after its bookmark.' }
        $stream.Position = $Offset
        $reader = [IO.StreamReader]::new($stream, [Text.Encoding]::UTF8, $false)
        try { $lines = $reader.ReadToEnd() -split '\r?\n' }
        finally { $reader.Dispose() }
        # The last split segment is empty or a line still being written.
        for ($i = 0; $i -lt ($lines.Length - 1); $i++) {
            if ($lines[$i].Trim()) { $lines[$i] | ConvertFrom-Json }
        }
    } finally {
        $stream.Dispose()
    }
}


function Test-LabRebind {
    Confirm-RunningServices
    Confirm-Frontend (Request-LabHttp client1 'http://alpha.test:8080/') 'Frontend 1'
    $originalImage = Get-ProxyImageID
    Write-Host "  Original image: $originalImage"
    Use-LabTemporaryConfig -Port 8081 -Change {
        param($cfg)
        $cfg.http_listen_addr = ':8081'
    } -Exercise {
        Confirm-Frontend (Request-LabHttp client1 'http://alpha.test:8081/') 'Frontend 1'
        $refused = Invoke-LabDocker -Arguments @('compose', 'exec', '-T', 'client1', 'curl',
            '-sS', '--noproxy', '*', '--connect-timeout', '2', '--max-time', '3', 'http://alpha.test:8080/')
        if ($refused.Stderr.Trim()) { Write-Host "  $($refused.Stderr.Trim())" }
        Assert-LabCheck ($refused.ExitCode -eq 7 -and $refused.Stderr -match 'curl: \(7\)') (
            "Old internal port refuses connections (curl exit $($refused.ExitCode)).")
        $changedImage = Get-ProxyImageID
        Assert-LabCheck ($changedImage -eq $originalImage) "Recreated proxy uses the original image: $changedImage"
    }
    Confirm-Frontend (Request-LabHttp client1 'http://alpha.test:8080/') 'Frontend 1'
}

function Test-LabRouting {
    Confirm-Frontend (Request-LabHttp client1 'http://alpha.test:8080/') 'Frontend 1'
    Confirm-Frontend (Request-LabHttp client1 'http://beta.test:8080/') 'Frontend 2'
    $health = Request-LabHttp client1 'http://alpha.test:8080/health'
    Assert-LabCheck ($health.Status -eq 200 -and $health.Body.Trim() -ceq 'ok') (
        "Backend health status $($health.Status), body '$($health.Body.Trim())'.")
    $unknown = Request-LabHttp client1 'http://proxy:8080/' -CurlOptions @('-H', 'Host: unknown.test')
    Assert-LabCheck ($unknown.Status -eq 404) "Host unknown.test returned $($unknown.Status)."

    $offset = Get-LabLogOffset
    $get = Request-LabHttp client1 'http://alpha.test:8080/echo'
    $post = Request-LabHttp client1 'http://alpha.test:8080/echo' -CurlOptions @('--data-binary', 'route-check')
    $routes = @(Read-LabLogFrom $offset | Where-Object {
        $_.event -eq 'http_route_selected' -and $_.host -eq 'alpha.test:8080' -and $_.path -eq '/echo'
    })
    $routes | Format-Table method, path, upstream_group, upstream | Out-Host
    $getRoute = @($routes | Where-Object { $_.method -eq 'GET' -and $_.upstream_group -eq 'frontend1' })
    $postRoute = @($routes | Where-Object { $_.method -eq 'POST' -and $_.upstream_group -eq 'backend' })
    Assert-LabCheck ($get.Status -eq 404 -and $getRoute.Count -eq 1) 'GET /echo selected Frontend 1 and returned 404.'
    Assert-LabCheck ($post.Status -eq 200 -and $post.Body -ceq 'route-check' -and $postRoute.Count -eq 1) (
        "POST /echo selected backend, returned $($post.Status), and echoed '$($post.Body)'.")
}

function Test-LabBinaryEcho {
    $probe = @'
set -eu
d=$(mktemp -d)
trap 'rm -f "$d/input" "$d/output" "$d/headers"; rmdir "$d"' EXIT
printf 'first line\r\n\000second line\377\n' > "$d/input"
curl -sS --noproxy '*' --connect-timeout 3 --max-time 10 -D "$d/headers" \
    -o "$d/output" -w 'HTTP_STATUS=%{http_code}\n' --data-binary @"$d/input" \
    http://alpha.test:8080/echo
cat "$d/headers"
printf 'INPUT_BYTES='
wc -c < "$d/input"
printf 'OUTPUT_BYTES='
wc -c < "$d/output"
if cmp "$d/input" "$d/output"; then
    printf 'CMP=identical\n'
else
    printf 'CMP=different\n'
    exit 1
fi
'@
    $result = Invoke-LabDocker -Arguments @('compose', 'exec', '-T', 'client1', 'sh', '-s') `
        -InputText ($probe + "`n") -Description 'docker compose exec -T client1 sh -s (binary POST http://alpha.test:8080/echo, then cmp)'
    Confirm-DockerResult $result 'Binary echo and cmp'
    Write-Host $result.Stdout.TrimEnd()
    $wire = $result.Stdout -replace "`r`n", "`n"
    Assert-LabCheck ($wire -cmatch '(?m)^HTTP_STATUS=200$') 'Binary echo returned HTTP 200.'
    Assert-LabCheck ($wire -match '(?m)^Content-Type:[ \t]*application/octet-stream[ \t]*$') 'Echo response has the binary media type.'
    $inSize = [regex]::Match($wire, '(?m)^INPUT_BYTES=[ \t]*(\d+)$')
    $outSize = [regex]::Match($wire, '(?m)^OUTPUT_BYTES=[ \t]*(\d+)$')
    Assert-LabCheck ($inSize.Success -and $outSize.Success -and $inSize.Groups[1].Value -eq $outSize.Groups[1].Value -and
        $wire -cmatch '(?m)^CMP=identical$') 'Input and output byte counts match, and cmp confirmed identical bytes.'
    $length = [regex]::Matches($wire, '(?im)^Content-Length:[ \t]*(.*)$')
    $coding = [regex]::Matches($wire, '(?im)^Transfer-Encoding:[ \t]*(.*)$')
    $fixed = $length.Count -eq 1 -and $coding.Count -eq 0 -and $length[0].Groups[1].Value.Trim() -eq $inSize.Groups[1].Value
    $chunked = $length.Count -eq 0 -and $coding.Count -eq 1 -and $coding[0].Groups[1].Value.Trim() -eq 'chunked'
    Assert-LabCheck ($fixed -or $chunked) 'Response uses matching Content-Length or valid chunked framing decoded by curl.'
}

function Test-LabHeaders {
    $id = Invoke-LabDocker -Arguments @('compose', 'ps', '-q', 'client1')
    Confirm-DockerResult $id 'Finding client1'
    if (-not $id.Stdout.Trim()) { throw 'client1 container ID is missing.' }
    $address = Invoke-LabDocker -Arguments @('inspect', '--format', '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}', $id.Stdout.Trim())
    Confirm-DockerResult $address 'Inspecting client1 IP'
    $clientIP = $address.Stdout.Trim()
    Assert-LabCheck ($clientIP -match '^\d+\.\d+\.\d+\.\d+$') "Docker reports client1 IP $clientIP."

    $direct = Request-LabHttp client1 'http://frontend1:3000/inspect'
    Write-Host $direct.Head
    Assert-LabCheck ($direct.Status -eq 200 -and $direct.Headers['Connection'] -match '(?:^|,\s*)X-Test(?:,|$)' -and
        $direct.Headers['X-Test'] -eq 'response' -and $direct.Headers['X-End-To-End'] -eq 'preserved') (
        'Direct frontend response contains the test header, its Connection nomination, and the end-to-end header.')
    $proxied = Request-LabHttp client1 'http://alpha.test:8080/inspect' -CurlOptions @(
        '-H', 'Connection: X-Test', '-H', 'X-Test: request', '-H', 'X-Forwarded-For: 192.0.2.1')
    Write-Host $proxied.Head
    Write-Host $proxied.Body.TrimEnd()
    Assert-LabCheck ($proxied.Status -eq 200) "Proxied inspection returned $($proxied.Status)."
    $inspect = $proxied.Body | ConvertFrom-Json
    Assert-LabCheck ($inspect.x_test -ceq '' -and $inspect.connection -eq 'close') (
        'Upstream inspection has an empty X-Test and Connection: close.')
    Assert-LabCheck (-not $proxied.Headers.ContainsKey('X-Test') -and $proxied.Headers['X-End-To-End'] -ceq 'preserved') (
        'Proxied response filters X-Test and preserves X-End-To-End.')
    Assert-LabCheck ($inspect.host -eq 'frontend1:3000' -and $inspect.x_forwarded_for -eq $clientIP -and
        $inspect.x_forwarded_host -eq 'alpha.test:8080' -and $inspect.x_forwarded_proto -eq 'http' -and
        $inspect.via -match '1\.1 cn-reverse-proxy' -and $proxied.Headers['Via'] -match '1\.1 cn-reverse-proxy') (
        'Host, peer IP, original host, protocol, and Via match the live request and response.')
}

function Test-LabRoundRobin {
    Restart-LabProxy
    foreach ($expected in @('Frontend 1', 'Frontend 2', 'Frontend 1', 'Frontend 2')) {
        Confirm-Frontend (Request-LabHttp client1 'http://alpha.test:8080/balanced') $expected
    }
}

function Test-LabQuota {
    Use-LabTemporaryConfig -Port 8080 -Change {
        param($cfg)
        $cfg.rate_limit.max_requests = 3
        $cfg.rate_limit.window_seconds = 60
    } -Exercise {
        param($window)
        $url = 'http://alpha.test:8080/balanced'
        $responses = @(1..4 | ForEach-Object { Request-LabHttp client1 $url })
        $sinceRejection = [Diagnostics.Stopwatch]::StartNew()
        $observed = ($responses | ForEach-Object { $_.Status }) -join ','
        Assert-LabCheck ($observed -eq '200,200,200,429') "Client1 statuses: $observed."
        Write-Host $responses[-1].Head
        $retry = 0
        Assert-LabCheck ([int]::TryParse($responses[-1].Headers['Retry-After'], [ref]$retry) -and $retry -ge 1 -and $retry -le 60) (
            "Retry-After: $($responses[-1].Headers['Retry-After']) seconds.")
        Confirm-Frontend (Request-LabHttp client2 $url) 'Frontend 2'
        Assert-LabCheck ($window.Elapsed.TotalSeconds -lt 60) 'Client2 received the next rotation slot within the first window.'
        $remaining = [int][Math]::Max([double]0, [Math]::Ceiling($retry - $sinceRejection.Elapsed.TotalSeconds))
        Write-Host "  Waiting $remaining seconds for the real fixed window to expire." -ForegroundColor Cyan
        if ($remaining -gt 0) { Start-Sleep -Seconds $remaining }
        $reset = Request-LabHttp client1 $url
        Assert-LabCheck ($reset.Status -eq 200) "Client1 returned $($reset.Status) after the window expired."
    }
}

function Read-LabSshMarker([Diagnostics.Process]$Process, [string]$Marker, [int]$TimeoutSeconds) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $received = @()
    while ($timer.ElapsedMilliseconds -lt ($TimeoutSeconds * 1000)) {
        $line = $Process.StandardOutput.ReadLineAsync()
        $remaining = [int][Math]::Max([long]1, ($TimeoutSeconds * 1000) - $timer.ElapsedMilliseconds)
        if (-not $line.Wait($remaining) -or $null -eq $line.Result) { break }
        Write-Host "  SSH > $($line.Result)"
        if ($line.Result -ceq $Marker) { return $received }
        $received += $line.Result
    }
    throw "SSH did not produce the authenticated remote marker $Marker within $TimeoutSeconds seconds."
}

function Test-LabSsh {
    $direct = Invoke-LabDocker -Arguments @('compose', 'exec', '-T', 'ssh-server', 'hostname')
    Confirm-DockerResult $direct 'Reading SSH server hostname'
    $serverName = $direct.Stdout.Trim()
    Assert-LabCheck (-not [string]::IsNullOrWhiteSpace($serverName)) "Direct SSH server hostname: $serverName."

    # Load the existing lab credential. Send it only through the Docker stdin
    # pipe, then let an isolated askpass helper supply it to OpenSSH.
    $serverDockerfile = Join-Path $repoRoot 'docker\ssh-server.Dockerfile'
    $credential = [regex]::Match((Get-Content -LiteralPath $serverDockerfile -Raw), "echo 'labuser:([^']+)'")
    if (-not $credential.Success) { throw 'The documented labuser credential could not be located in the SSH Dockerfile.' }
    $password = $credential.Groups[1].Value
    $sessionDir = '/tmp/cn-verify-ssh-' + [guid]::NewGuid().ToString('N')
    $bootstrap = @'
set -eu
umask 077
session=$1
mkdir "$session"
trap 'rm -f "$session/password" "$session/askpass" "$session/known_hosts"; rmdir "$session"' EXIT
IFS= read -r password
printf '%s\n' "$password" > "$session/password"
unset password
cat > "$session/askpass" <<'ASKPASS'
#!/bin/sh
exec cat "$CN_VERIFY_PASSWORD_FILE"
ASKPASS
chmod 700 "$session/askpass"
export SSH_ASKPASS="$session/askpass" SSH_ASKPASS_REQUIRE=force DISPLAY=:0
export CN_VERIFY_PASSWORD_FILE="$session/password"
timeout -k 3 55 ssh -F /dev/null -T -o PreferredAuthentications=password \
    -o PubkeyAuthentication=no -o NumberOfPasswordPrompts=1 -o ConnectTimeout=5 \
    -o ConnectionAttempts=5 -o StrictHostKeyChecking=accept-new -o UpdateHostKeys=no \
    -o UserKnownHostsFile="$session/known_hosts" -o GlobalKnownHostsFile=/dev/null \
    -p 2222 labuser@proxy \
    'set -e; printf "HOSTNAME="; hostname; printf "USER="; whoami; printf "__CN_SSH_READY__\n"; exec sh -s'
'@
    $bootstrap = $bootstrap -replace "`r`n", "`n"
    $arguments = @('compose', 'exec', '-T', 'client1', 'sh', '-c', $bootstrap, 'cn-verify', $sessionDir)
    $process = Start-LabDockerProcess $arguments 'docker compose exec -T client1 (OpenSSH to labuser@proxy:2222 with isolated SSH_ASKPASS)'
    try {
        $stderr = $process.StandardError.ReadToEndAsync()
        $process.StandardInput.NewLine = "`n"
        $process.StandardInput.WriteLine($password)
        $before = @(Read-LabSshMarker $process '__CN_SSH_READY__' 25)
        Assert-LabCheck ($before -ccontains "HOSTNAME=$serverName" -and $before -ccontains 'USER=labuser') (
            'Authenticated remote hostname matches ssh-server and whoami returned labuser.')
        Assert-LabCheck (-not $process.HasExited) 'SSH stayed open after the remote ready marker.'

        Confirm-Frontend (Request-LabHttp client2 'http://beta.test:8080/') 'Frontend 2'
        Assert-LabCheck (-not $process.HasExited) 'The same SSH process is still open after HTTP returned.'
        $process.StandardInput.WriteLine('printf "USER_AFTER="; whoami && printf "__CN_SSH_AFTER__\n"')
        $process.StandardInput.Close()
        $after = @(Read-LabSshMarker $process '__CN_SSH_AFTER__' 8)
        Assert-LabCheck ($after -ccontains 'USER_AFTER=labuser') 'The same remote shell ran whoami after concurrent HTTP.'
        if (-not $process.WaitForExit(8000)) { throw 'SSH did not exit after its input closed.' }
        $exitCode = $process.ExitCode
        Assert-LabCheck ($exitCode -eq 0) "SSH and temporary session cleanup exited with code $exitCode."
    } finally {
        try {
            # Closing the input lets the remote shell exit. The container-side
            # watchdog bounds cleanup if the SSH server stops responding.
            try { $process.StandardInput.Close() } catch { }
            if (-not $process.WaitForExit(60000)) {
                Write-Host '  WARNING SSH command did not exit after its watchdog deadline.' -ForegroundColor Yellow
            }
            if ($stderr -and $stderr.Wait(3000) -and $stderr.Result.Trim()) {
                Write-Host ($stderr.Result.Trim().Replace($password, '[redacted]')) -ForegroundColor Yellow
            }
        } finally {
            Close-LabDockerProcess $process
            $cleanup = Invoke-LabDocker -Arguments @('compose', 'exec', '-T', 'client1', 'sh', '-c',
                'test ! -e "$1" || { rm -f "$1/password" "$1/askpass" "$1/known_hosts" && rmdir "$1"; }',
                'cn-verify', $sessionDir) -Description 'docker compose exec -T client1 (check and remove the temporary SSH helper directory)' -TimeoutSeconds 10
            Confirm-DockerResult $cleanup 'Cleaning up the temporary SSH helper'
        }
    }
}

function Wait-LabHttpService([string]$Service, [string]$Path) {
    $url = "http://$($Service):3000$Path"
    $result = Invoke-LabDocker -Arguments @('compose', 'exec', '-T', 'client1', 'curl',
        '-fsS', '--noproxy', '*', '--connect-timeout', '2', '--max-time', '4',
        '--retry', '5', '--retry-connrefused', '--retry-delay', '1', '--retry-max-time', '12',
        '-o', '/dev/null', $url) -TimeoutSeconds 18
    Confirm-DockerResult $result "Waiting for $Service to serve HTTP"
}

function Test-LabFailureIsolation {
    try {
        $stopped = Invoke-LabDocker -Arguments @('compose', 'stop', 'frontend1')
        Confirm-DockerResult $stopped 'Stopping frontend1'
        $alpha = Request-LabHttp client1 'http://alpha.test:8080/'
        Write-Host $alpha.Body.TrimEnd()
        Assert-LabCheck ($alpha.Status -eq 502) "Alpha returned $($alpha.Status) with frontend1 stopped."
        Confirm-Frontend (Request-LabHttp client1 'http://beta.test:8080/') 'Frontend 2'
    } finally {
        try {
            $restored = Invoke-LabDocker -Arguments @('compose', 'start', 'frontend1')
            Confirm-DockerResult $restored 'Restoring frontend1'
            Wait-LabHttpService frontend1 '/'
            Write-Host '  PASS Frontend 1 is serving direct HTTP again.' -ForegroundColor Green
        } catch {
            $script:labUnsafe = $true
            throw
        }
    }
    Confirm-Frontend (Request-LabHttp client1 'http://alpha.test:8080/') 'Frontend 1'
}

function Get-LabLifecycle([long]$Offset, [string]$RequestHost, [int]$Status) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    do {
        $records = @(Read-LabLogFrom $Offset | Where-Object {
            $_.host -ceq $RequestHost -and $_.method -eq 'GET' -and $_.path -eq '/'
        })
        if ($records.event -contains 'http_request_completed') { break }
        Start-Sleep -Milliseconds 250
    } while ($timer.Elapsed.TotalSeconds -lt 6)

    $expectedEvents = 'http_request_received,http_route_selected,http_response_ready,http_request_completed'
    $ids = @($records | ForEach-Object { $_.request_id } | Select-Object -Unique)
    $records | Format-Table event, request_id, upstream, status, outcome -AutoSize | Out-Host
    Assert-LabCheck (($records.event -join ',') -ceq $expectedEvents -and $ids.Count -eq 1 -and
        -not [string]::IsNullOrWhiteSpace($ids[0])) "Four ordered events share request ID $($ids -join ', ') for Host $RequestHost."
    Assert-LabCheck ($records[2].status -eq $Status -and $records[3].status -eq $Status) (
        "Response-ready and completed records both match curl's HTTP $Status.")
    return $records
}

function Test-LabLogging {
    Assert-LabCheck ([IO.File]::Exists($logPath)) "Host log is available at $logPath."
    # A unique Host port tags these requests without changing the route or
    # forwarding destination. Only read data appended after each bookmark.
    $tag = Get-Random -Minimum 30000 -Maximum 65000
    $firstHost = "alpha.test:$tag"
    $offset = Get-LabLogOffset
    $response = Request-LabHttp client1 'http://alpha.test:8080/' -CurlOptions @('-H', "Host: $firstHost")
    Confirm-Frontend $response 'Frontend 1'
    $first = @(Get-LabLifecycle $offset $firstHost $response.Status)
    $firstID = $first[0].request_id
    $firstSnapshot = ConvertTo-Json -InputObject $first -Depth 10 -Compress
    $throughFirst = Get-LabLogOffset

    $currentRun = @(Read-LabLogFrom $script:runLogOffset)
    foreach ($code in 404, 429, 502) {
        $errorRecord = $currentRun | Where-Object { $_.event -eq 'http_error' -and $_.status -eq $code } | Select-Object -Last 1
        if ($errorRecord) {
            $errorRecord | Format-Table request_id, status, category, retry_after_seconds -AutoSize | Out-Host
        } else {
            Write-Host "  WARNING No HTTP $code error record from this run." -ForegroundColor Yellow
        }
    }
    $tcpRecord = $currentRun | Where-Object { $_.event -eq 'tcp_connection_completed' -and $_.outcome -eq 'completed' } |
        Select-Object -Last 1
    if ($tcpRecord) {
        $tcpRecord | Format-List connection_id, upstream, outcome, bytes_client_to_upstream, bytes_upstream_to_client | Out-Host
    } else {
        Write-Host '  WARNING No successful TCP completion record from this run.' -ForegroundColor Yellow
    }

    Restart-LabProxy
    Assert-LabCheck ([IO.File]::Exists($logPath) -and (Get-LabLogOffset) -ge $throughFirst) 'Host log remains present after recreation.'
    $persisted = @(Read-LabLogFrom $offset | Where-Object { $_.request_id -ceq $firstID })
    Assert-LabCheck ((ConvertTo-Json -InputObject $persisted -Depth 10 -Compress) -ceq $firstSnapshot) (
        "The four original records for $firstID survived recreation.")
    $newOffset = Get-LabLogOffset
    $newHost = "alpha.test:$($tag + 1)"
    $newResponse = Request-LabHttp client1 'http://alpha.test:8080/' -CurlOptions @('-H', "Host: $newHost")
    Confirm-Frontend $newResponse 'Frontend 1'
    $new = @(Get-LabLifecycle $newOffset $newHost $newResponse.Status)
    Assert-LabCheck ($new[0].request_id -cne $firstID -and (Get-LabLogOffset) -gt $newOffset) (
        "New request $($new[0].request_id) appended distinct records to the host log.")
}

$scenarios = @(
    @{ Number = 1; Name = 'Configuration and port rebinding'; Purpose = 'Check all seven services, rebind the HTTP port, and compare image IDs.'; Action = 'Test-LabRebind' }
    @{ Number = 2; Name = 'Domain, path, and method routing'; Purpose = 'Identify live upstreams and check the unmatched-host response.'; Action = 'Test-LabRouting' }
    @{ Number = 3; Name = 'Binary HTTP forwarding'; Purpose = 'Compare binary request and response bytes inside Alpine and inspect framing.'; Action = 'Test-LabBinaryEcho' }
    @{ Number = 4; Name = 'HTTP header filtering'; Purpose = 'Compare direct and proxied inspection responses and forwarding fields.'; Action = 'Test-LabHeaders' }
    @{ Number = 5; Name = 'Round-robin balancing'; Purpose = 'Observe four consecutive upstream choices from a fresh rotation.'; Action = 'Test-LabRoundRobin' }
    @{ Number = 6; Name = 'Fixed-window rate limiting'; Purpose = 'Exercise a 60-second window, separate client quotas, and reset.'; Action = 'Test-LabQuota' }
    @{ Number = 7; Name = 'SSH with concurrent HTTP'; Purpose = 'Verify the remote identity before and after a client2 HTTP request.'; Action = 'Test-LabSsh' }
    @{ Number = 8; Name = 'Upstream failure isolation'; Purpose = 'Observe the failing route, healthy route, and frontend recovery.'; Action = 'Test-LabFailureIsolation' }
    @{ Number = 9; Name = 'Log correlation and persistence'; Purpose = 'Find fresh correlated records and prove that they survive recreation.'; Action = 'Test-LabLogging' }
)
$selected = @($scenarios | Where-Object { -not $singleScenario -or $_.Number -eq $Scenario })
$results = @()
$preflightPassed = $false
$labChecksPassed = $true
$transcribing = $false

try {
    if ($Transcript) {
        $directory = Split-Path -Parent $logPath
        [void][IO.Directory]::CreateDirectory($directory)
        $stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
        $suffix = [guid]::NewGuid().ToString('N').Substring(0, 8)
        $transcriptFile = Join-Path $directory "verification-$stamp-$suffix.txt"
        Start-Transcript -LiteralPath $transcriptFile -ErrorAction Stop | Out-Null
        $transcribing = $true
        Write-Host "Transcript: $transcriptFile"
    }

    Write-Host "CN Reverse Proxy verification - $Mode" -ForegroundColor Cyan
    Write-Host 'Lab preflight' -ForegroundColor Cyan
    Confirm-LabDefaults
    $script:dockerExe = (Get-Command docker.exe -CommandType Application | Select-Object -First 1).Source
    $script:runLogOffset = Get-LabLogOffset
    $startup = Invoke-LabDocker -Arguments @('compose', 'up', '-d', '--no-build', '--no-recreate', '--pull', 'never') -TimeoutSeconds 60
    Confirm-DockerResult $startup 'Starting the lab from existing images'
    Confirm-RunningServices
    Wait-LabProxy 8080
    Wait-LabHttpService frontend1 '/'
    Wait-LabHttpService frontend2 '/'
    Wait-LabHttpService backend '/health'
    $preflightPassed = $true

    foreach ($item in $selected) {
        if ($script:labUnsafe) { break }
        Write-Host "`nScenario $($item.Number) - $($item.Name)" -ForegroundColor Cyan
        Write-Host "  $($item.Purpose)"
        $timer = [Diagnostics.Stopwatch]::StartNew()
        $outcome = 'PASS'
        try {
            & $item.Action
        } catch {
            $outcome = 'FAIL'
            Write-Host "  FAIL $($_.Exception.Message)" -ForegroundColor Red
        }
        $timer.Stop()
        $elapsed = '{0:F1}s' -f $timer.Elapsed.TotalSeconds
        $color = if ($outcome -eq 'PASS') { 'Green' } else { 'Red' }
        Write-Host "  Scenario $($item.Number) $outcome ($elapsed)" -ForegroundColor $color
        $results += [pscustomobject]@{ Number = $item.Number; Scenario = $item.Name; Result = $outcome; Elapsed = $elapsed }
        if ($Mode -eq 'Demo' -and $results.Count -lt $selected.Count -and -not $script:labUnsafe) {
            [void](Read-Host 'Press Enter to continue after your explanation')
        }
    }
} catch {
    $labChecksPassed = $false
    Write-Host "FAIL Verification setup or execution: $($_.Exception.Message)" -ForegroundColor Red
} finally {
    if ($preflightPassed) {
        Write-Host "`nFinal lab checks" -ForegroundColor Cyan
        try {
            Confirm-LabDefaults
            Confirm-RunningServices
        } catch {
            $labChecksPassed = $false
            Write-Host "FAIL Final lab checks: $($_.Exception.Message)" -ForegroundColor Red
        }
    }
    foreach ($item in $selected) {
        if ($results.Number -notcontains $item.Number) {
            $results += [pscustomobject]@{ Number = $item.Number; Scenario = $item.Name; Result = 'NOT RUN'; Elapsed = '-' }
        }
    }
    $passed = @($results | Where-Object { $_.Result -eq 'PASS' }).Count
    $failed = @($results | Where-Object { $_.Result -eq 'FAIL' }).Count
    $notRun = @($results | Where-Object { $_.Result -eq 'NOT RUN' }).Count
    Write-Host "`nVerification summary" -ForegroundColor Cyan
    $results | Format-Table Number, Scenario, Result, Elapsed -AutoSize | Out-Host
    Write-Host "$passed passed, $failed failed, $notRun not run."
    $success = $labChecksPassed -and -not $script:labUnsafe -and $failed -eq 0 -and $notRun -eq 0
    if ($success) { Write-Host 'Overall PASS' -ForegroundColor Green }
    else { Write-Host 'Overall FAIL' -ForegroundColor Red }
    if ($transcribing) { Stop-Transcript | Out-Null }
}
if ($success) { exit 0 }
exit 1
