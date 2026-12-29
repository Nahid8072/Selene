#requires -Version 5.1
param([switch]$OpenBrowser, [string]$PreservedData = '~/selene-smoke-data')
$ErrorActionPreference = 'Stop'
$launcher = Join-Path (Split-Path -Parent $PSScriptRoot) 'selene.ps1'
$project = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$linuxProject = ((& wsl.exe -d Ubuntu-24.04 --exec wslpath -a -u $project) -join '').Trim()
$fixture = $null
$foreign = $false
$occupied = $false
$count = 0
function Fixture([string]$Action, $Values = @{}, [switch]$Postgres) {
    $req = @{ action = $Action; project = $linuxProject; data = $PreservedData }
    if ($null -ne $fixture) { $req.root = $fixture.root }
    foreach ($key in $Values.Keys) { $req[$key] = $Values[$key] }
    $old = $OutputEncoding
    try {
        $OutputEncoding = New-Object System.Text.UTF8Encoding($false)
        $arguments = @('-d', 'Ubuntu-24.04')
        if ($Postgres) { $arguments += @('-u', 'postgres') }
        $arguments += @('--exec', 'python3', '-B', "$linuxProject/scripts/tests/launcher_fixture.py")
        $raw = ($req | ConvertTo-Json -Depth 6 -Compress) | & wsl.exe @arguments
        if ($LASTEXITCODE -ne 0) { throw "Fixture failed: $Action" }
        return ($raw -join "`n") | ConvertFrom-Json
    } finally { $OutputEncoding = $old }
}
function Invoke-Launcher([string]$Action, [switch]$Fails, [switch]$Browser) {
    $arguments = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $launcher, $Action, '-Config', $fixture.config, '-TimeoutSeconds', '8', '-Json')
    if (-not $Browser) { $arguments += '-NoBrowser' }
    $raw = & powershell.exe @arguments
    $code = $LASTEXITCODE
    $reply = ($raw -join "`n") | ConvertFrom-Json
    if ($Fails) { if ($code -eq 0 -or $reply.ok) { throw "Expected $Action to fail" } }
    elseif ($code -ne 0 -or -not $reply.ok) { throw "$Action failed: $($reply.error)" }
    return $reply
}
function Passed([string]$Name) { $script:count++; Write-Host "PASS $Name" }
try {
    $before = Fixture 'preserved_snapshot'
    $dbBefore = Fixture 'database_snapshot' -Postgres
    $fixture = Fixture 'setup'
    $first = Invoke-Launcher 'start' -Browser:$OpenBrowser
    if (-not $first.database_ready -or $first.frontend -ne 'active' -or -not $first.session_anchor) { throw 'First startup was not ready or anchored' }
    Passed 'first startup and Windows readiness'
    $ids = Fixture 'identities'
    $repeat = Invoke-Launcher 'start'
    $afterIDs = Fixture 'identities'
    if ($repeat.started.Count -ne 0 -or $ids.backend -ne $afterIDs.backend -or $ids.frontend -ne $afterIDs.frontend) { throw 'Repeated start replaced services' }
    Passed 'repeated startup preserves systemd invocation identities'
    $healthy = Invoke-Launcher 'status'
    if (-not $healthy.database_ready -or -not $healthy.session_anchor) { throw 'Healthy status incorrect' }
    if ((Invoke-WebRequest -UseBasicParsing "$($first.frontend_url)/src/main.tsx" -TimeoutSec 5).StatusCode -ne 200) { throw 'Frontend module failed' }
    Passed 'healthy status and frontend module delivery'
    $logs = Invoke-Launcher 'logs'
    if ($logs.logs -notmatch 'VITE' -or $logs.logs -match '\b[0-9a-f]{64}\b') { throw 'Logs missing or ownership cookie disclosed' }
    Passed 'real logs with ownership cookie redacted'
    if ($OpenBrowser) { $null = Invoke-Launcher 'open'; Passed 'open in Windows browser' }
    $null = Invoke-Launcher 'stop'
    $stopped = Invoke-Launcher 'status'
    if ($stopped.backend -eq 'active' -or $stopped.frontend -eq 'active' -or $stopped.session_anchor) { throw 'Stop failed' }
    Passed 'normal shutdown preserves PostgreSQL'
    $null = Fixture 'configure' @{ values = @{ database_url = 'postgres://selene@127.0.0.1:1/selene' } }
    $null = Invoke-Launcher 'start' -Fails
    Passed 'PostgreSQL unavailable'
    foreach ($path in @('/tmp/selene-launcher-deliberately-missing', '/mnt/h')) {
        $null = Fixture 'configure' @{ values = @{ data_dir = $path } }
        $null = Invoke-Launcher 'start' -Fails
    }
    Passed 'missing and Windows-mounted data rejected'
    $null = Fixture 'configure'
    $null = Fixture 'backend_failure'
    $null = Invoke-Launcher 'start' -Fails
    $failed = Invoke-Launcher 'status'
    if ($failed.backend -eq 'active' -or $failed.frontend -eq 'active') { throw 'Backend failure left a service active' }
    $null = Fixture 'clear_backend_failure'
    Passed 'backend startup failure rolls back safely'
    $null = Fixture 'frontend_failure'
    $null = Invoke-Launcher 'start' -Fails
    $failed = Invoke-Launcher 'status'
    if ($failed.backend -eq 'active' -or $failed.frontend -eq 'active') { throw 'Partial startup survived rollback' }
    Passed 'frontend startup failure rolls back new backend'
    $null = Fixture 'configure'
    $null = Fixture 'occupy'; $occupied = $true
    Start-Sleep -Milliseconds 400
    $null = Invoke-Launcher 'start' -Fails
    if ((Invoke-WebRequest -UseBasicParsing $first.frontend_url -TimeoutSec 5).StatusCode -ne 200) { throw 'Unrelated port owner stopped' }
    $null = Fixture 'release_port'; $occupied = $false
    Passed 'occupied port leaves unrelated listener untouched'
    $windowsListener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, 0)
    try {
        $windowsListener.Start()
        $null = Fixture 'configure' @{ values = @{ frontend_port = $windowsListener.LocalEndpoint.Port } }
        $null = Invoke-Launcher 'start' -Fails
        if (-not $windowsListener.Server.IsBound) { throw 'Windows listener was stopped' }
        $failed = Invoke-Launcher 'status'
        if ($failed.backend -eq 'active' -or $failed.frontend -eq 'active') { throw 'Windows readiness failure left new services active' }
        Passed 'Windows port conflict rolls back only new Selene services'
    } finally { $windowsListener.Stop(); $null = Fixture 'configure' }
    $null = Fixture 'foreign_unit'; $foreign = $true
    $null = Invoke-Launcher 'stop' -Fails
    if (-not (Fixture 'foreign_alive').alive) { throw 'Foreign unit stopped' }
    $null = Fixture 'release_foreign'; $foreign = $false
    Passed 'foreign unit collision refuses termination'
    $null = Invoke-Launcher 'start'
    $null = Invoke-Launcher 'stop'
    $null = Invoke-Launcher 'stop'
    Passed 'restart with stale ownership record and idempotent stop'
    $after = Fixture 'preserved_snapshot'
    $dbAfter = Fixture 'database_snapshot' -Postgres
    if ($before.hash -ne $after.hash -or $dbBefore.hash -ne $dbAfter.hash) { throw 'Preserved data changed' }
    Passed 'existing database, mirrors, and benchmark artifacts unchanged'
    Write-Host "Completed $count integration checks through Windows PowerShell."
} finally {
    if ($null -ne $fixture) {
        if ($occupied) { $null = Fixture 'release_port' }
        if ($foreign) { $null = Fixture 'release_foreign' }
        $null = Invoke-Launcher 'stop'
        $null = Fixture 'teardown'
    }
}
