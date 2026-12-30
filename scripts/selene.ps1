#requires -Version 5.1
[CmdletBinding()]
param(
    [Parameter(Position = 0, Mandatory = $true)]
    [ValidateSet('start', 'status', 'stop', 'logs', 'open')][string]$Command,
    [ValidatePattern('^[A-Za-z0-9._-]+$')][string]$Distribution = 'Ubuntu-24.04',
    [string]$Config = '~/.config/selene/launcher.json',
    [ValidateRange(5, 300)][int]$TimeoutSeconds = 60,
    [switch]$NoBrowser,
    [switch]$Json
)

$ErrorActionPreference = 'Stop'
$project = Split-Path -Parent $PSScriptRoot

function Invoke-LinuxLauncher([string]$Action, $Rollback = $null) {
    $request = @{ action = $Action; project = $script:linuxProject; config = $Config; timeout = $TimeoutSeconds }
    if ($null -ne $Rollback) { $request.rollback = $Rollback }
    $wire = $request | ConvertTo-Json -Depth 8 -Compress
    $oldEncoding = $OutputEncoding
    try {
        $OutputEncoding = New-Object System.Text.UTF8Encoding($false)
        $result = $wire | & wsl.exe -d $Distribution --exec python3 "$script:linuxProject/scripts/selene_wsl.py"
        $exitCode = $LASTEXITCODE
    } finally { $OutputEncoding = $oldEncoding }
    $text = ($result -join "`n").Replace([string][char]0, '')
    try { $reply = $text | ConvertFrom-Json } catch { throw 'The WSL launcher did not return a valid response. Check WSL and Python 3.' }
    if ($exitCode -ne 0 -or -not $reply.ok) { throw $reply.error }
    return $reply
}

function Wait-WindowsReadiness($Reply) {
    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
    do {
        try {
            $health = Invoke-RestMethod -Uri "$($Reply.backend_url)/healthz" -TimeoutSec 2
            $ready = Invoke-RestMethod -Uri "$($Reply.backend_url)/readyz" -TimeoutSec 2
            $front = Invoke-WebRequest -UseBasicParsing -Uri $Reply.frontend_url -TimeoutSec 2
            if ($health.status -eq 'up' -and $ready.status -eq 'ready' -and $front.StatusCode -eq 200 -and $front.Content.Contains('/@vite/client')) { return }
        } catch { }
        Start-Sleep -Milliseconds 300
    } while ([DateTime]::UtcNow -lt $deadline)
    throw 'Windows cannot reach the ready Selene services. Check Windows port conflicts, WSL localhost forwarding, and firewall settings.'
}

function Start-WslSessionAnchor {
    $encoded = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($script:linuxProject))
    # A Windows checkout path cannot contain a double quote; quote spaces for
    # Windows PowerShell's native argument serialization. No shell is invoked.
    $arguments = @('-d', $Distribution, '--exec', 'python3', '-B', "`"$script:linuxProject/scripts/selene_wsl.py`"", '--hold', $encoded)
    $null = Start-Process -FilePath wsl.exe -ArgumentList $arguments -WindowStyle Hidden -PassThru
    $deadline = [DateTime]::UtcNow.AddSeconds(5)
    do {
        if ((Invoke-LinuxLauncher 'anchor').held) { return }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $deadline)
    throw 'The hidden WSL session could not be established.'
}

try {
    if (-not (Get-Command wsl.exe -ErrorAction SilentlyContinue)) { throw 'Install WSL2 and Ubuntu 24.04 before using this launcher.' }
    $inventory = ((& wsl.exe --list --verbose) -join "`n").Replace([string][char]0, '')
    if ($LASTEXITCODE -ne 0) { throw 'Cannot query WSL distributions.' }
    $match = [regex]::Match($inventory, '(?m)^\s*\*?\s*' + [regex]::Escape($Distribution) + '\s+(\S+)\s+(\d+)\s*$')
    if (-not $match.Success -or $match.Groups[2].Value -ne '2') { throw 'The configured Ubuntu distribution must be installed as WSL2.' }
    $running = $match.Groups[1].Value -eq 'Running'
    if (-not $running -and $Command -ne 'start') {
        if ($Command -eq 'status' -or $Command -eq 'stop') {
            $reply = @{ ok = $true; wsl = 'stopped'; backend = 'not running'; frontend = 'not running'; postgres = 'unknown (WSL stopped)'; database_ready = $false }
        } else { throw 'WSL is stopped. Run start first.' }
    } else {
        $script:linuxProject = ((& wsl.exe -d $Distribution --exec wslpath -a -u $project) -join '').Trim()
        if ($LASTEXITCODE -ne 0 -or -not $script:linuxProject.StartsWith('/')) { throw 'Cannot translate the project path into WSL.' }
        $action = $Command
        if ($Command -eq 'open') { $action = 'status' }
        $reply = Invoke-LinuxLauncher $action
        if ($Command -eq 'start' -or $Command -eq 'open') {
            if ($reply.backend -ne 'active' -or $reply.frontend -ne 'active') { throw 'Selene is not running. Run start first.' }
            try {
                Wait-WindowsReadiness $reply
                if ($Command -eq 'start') {
                    Start-WslSessionAnchor
                    $reply | Add-Member -NotePropertyName session_anchor -NotePropertyValue $true -Force
                }
            }
            catch {
                if ($Command -eq 'start' -and $reply.started.Count -gt 0) {
                    $null = Invoke-LinuxLauncher 'rollback' @{ roles = @($reply.started); cookie = $reply.cookie }
                }
                throw
            }
            if ($Command -eq 'open' -or -not $NoBrowser) { Start-Process -FilePath $reply.frontend_url }
        }
    }
    # The ownership cookie is only an internal handshake, never public output.
    if ($reply -is [System.Collections.IDictionary]) { $reply.Remove('cookie') }
    else { $reply.PSObject.Properties.Remove('cookie') }
    if ($Json) { $reply | ConvertTo-Json -Depth 8 }
    elseif ($Command -eq 'logs') { $reply.logs }
    else {
        "WSL: $($reply.wsl)"
        "PostgreSQL: $($reply.postgres)"
        "Database ready: $($reply.database_ready)"
        "Backend: $($reply.backend) $($reply.backend_url)"
        "Frontend: $($reply.frontend) $($reply.frontend_url)"
        if ($reply.note) { $reply.note }
    }
} catch {
    if ($Json) { @{ ok = $false; error = $_.Exception.Message } | ConvertTo-Json -Compress }
    else { Write-Host "Selene: $($_.Exception.Message)" -ForegroundColor Red }
    exit 1
}
