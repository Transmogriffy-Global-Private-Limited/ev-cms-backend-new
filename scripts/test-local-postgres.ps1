#Requires -Version 7.2
<#
.SYNOPSIS
  Runs the backend checks and the PostgreSQL tests of THIS checkout against throwaway
  PostgreSQL 19 and 17 clusters that the script creates and deletes itself.

.DESCRIPTION
  One command, no database URL needed:

      pwsh ./scripts/test-local-postgres.ps1

  In order:
   1. Removes every PG* variable plus DATABASE_URL / TEST_DATABASE_URL for THIS process only
      (empty PGPORT/PGSERVICE values broke earlier runs). Restores them at the end.
   2. Source checks: gofmt, go vet, go build, docs verifier, OpenAPI parity test, git diff --check.
   3. For each PostgreSQL version found (19, then 17): initdb a NEW cluster in a temp folder,
      start it on a random free 127.0.0.1 port with a random password, create an empty database,
      run go test on it, then stop the cluster and delete the folder.
   4. Prints a PASS/FAIL table and, if anything failed, only the failing test lines (short enough
      to paste into chat). A full log is written to your Downloads folder.

  It never connects to an existing database, Windows service or port 5432, never touches a
  server, and never commits or pushes. Exit code 0 only when everything passed.

.PARAMETER Packages
  Go packages to test on PostgreSQL. Default ./... (everything).
  Example for one slice: -Packages ./src/cowpricing
.PARAMETER Run
  Optional go test -run filter, for re-running only failing tests.
.PARAMETER PgVersions
  Default 19,17. A version whose binaries are not found is reported as NOT_FOUND.
.PARAMETER Pg19Bin / Pg17Bin
  Optional bin folders (with initdb.exe, pg_ctl.exe, psql.exe, postgres.exe). Otherwise the
  script looks in C:\Program Files\PostgreSQL\<ver>\bin and
  %LOCALAPPDATA%\TransEV-CoW-C1-PG<ver>-TestTools\pg<ver>\pgsql\bin.
.PARAMETER SkipChecks
  Skip step 2 (source checks) and run only the PostgreSQL tests.
.PARAMETER KeepClusters
  Leave the clusters stopped but not deleted (for debugging).
#>
[CmdletBinding()]
param(
    [string[]]$Packages = @('./...'),
    [string]$Run,
    [ValidateSet('19', '17')][string[]]$PgVersions = @('19', '17'),
    [string]$Pg19Bin,
    [string]$Pg17Bin,
    [switch]$SkipChecks,
    [switch]$KeepClusters
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$ProgressPreference = 'SilentlyContinue'

$RepoRoot = Split-Path -Parent $PSScriptRoot
if (-not (Test-Path -LiteralPath (Join-Path $RepoRoot 'go.mod') -PathType Leaf)) { throw "Run this from the repository (go.mod not found in $RepoRoot)." }
# TRANSEV_PG_SELFTEST=1 lets the author dry-run this exact script on Linux. Not for normal use.
if (-not $IsWindows -and $env:TRANSEV_PG_SELFTEST -ne '1') { throw 'This script is for Windows (PowerShell 7).' }
function Exe([string]$Dir, [string]$Name) { if (-not $IsWindows) { $Name = $Name -replace '\.exe$', '' }; Join-Path $Dir $Name }

$Stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$Downloads = Join-Path $HOME 'Downloads'
if (-not (Test-Path -LiteralPath $Downloads -PathType Container)) { $Downloads = [IO.Path]::GetTempPath() }
$LogFile = Join-Path $Downloads "TransEV-PG-Tests-$Stamp.log"
$TempBase = if ($env:LOCALAPPDATA) { $env:LOCALAPPDATA } else { [IO.Path]::GetTempPath() }
$RunDir = Join-Path (Join-Path $TempBase 'TransEV-PG-Tests') "run-$Stamp"

# ---------------- logging with live progress ----------------
$script:Log = [IO.StreamWriter]::new($LogFile, $true, [Text.UTF8Encoding]::new($false))
$script:Log.AutoFlush = $true
function Log([string]$Line) { Write-Host $Line; $script:Log.WriteLine($Line) }
function Good([string]$Line) { Write-Host $Line -ForegroundColor Green; $script:Log.WriteLine($Line) }
function Bad([string]$Line) { Write-Host $Line -ForegroundColor Red; $script:Log.WriteLine($Line) }
$script:Clock = [Diagnostics.Stopwatch]::StartNew()
$script:StepNo = 0
function Elapsed { '{0:hh\:mm\:ss}' -f $script:Clock.Elapsed }
function Step([string]$Title) {
    $script:StepNo++
    $line = "[{0}] STEP {1}: {2}" -f (Elapsed), $script:StepNo, $Title
    Write-Host ''; Write-Host ('-' * 72) -ForegroundColor DarkCyan
    Write-Host $line -ForegroundColor Yellow
    Write-Host ('-' * 72) -ForegroundColor DarkCyan
    $script:Log.WriteLine(''); $script:Log.WriteLine($line)
}

# Lines worth pasting back: failing tests, package failures, panics, compile errors.
$script:FailLines = [Collections.Generic.List[string]]::new()
function Note-Failure([string]$Line) {
    if ($Line -match '^\s*--- FAIL|^FAIL\s|^panic:|^\S+\.go:\d+:\d+: |_test\.go:\d+: ' -and $script:FailLines.Count -lt 400) { $script:FailLines.Add($Line) }
}

# Runs a native command, streaming stdout+stderr live to console and log. Prints a heartbeat
# after 15 s of silence so a long compile or test never looks frozen. Returns the exit code.
function Invoke-Logged([string]$Exe, [string[]]$Arguments, [string]$Label) {
    $path = if (Test-Path -LiteralPath $Exe -PathType Leaf) { $Exe } else { (Get-Command $Exe -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source }
    Log ("[{0}] > {1} {2}" -f (Elapsed), [IO.Path]::GetFileName($path), ($Arguments -join ' '))
    $psi = [Diagnostics.ProcessStartInfo]::new($path)
    foreach ($a in $Arguments) { $psi.ArgumentList.Add($a) }
    $psi.WorkingDirectory = $RepoRoot
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $proc = [Diagnostics.Process]::Start($psi)
    $readers = @($proc.StandardOutput, $proc.StandardError)
    $tasks = @($null, $null); $done = @($false, $false)
    $cmdClock = [Diagnostics.Stopwatch]::StartNew(); $lastOut = $cmdClock.Elapsed
    while (-not ($done[0] -and $done[1])) {
        for ($i = 0; $i -lt 2; $i++) { if (-not $done[$i] -and $null -eq $tasks[$i]) { $tasks[$i] = $readers[$i].ReadLineAsync() } }
        $pending = [Threading.Tasks.Task[]]@($tasks | Where-Object { $null -ne $_ })
        [void][Threading.Tasks.Task]::WaitAny($pending, 1000)
        for ($i = 0; $i -lt 2; $i++) {
            if ($null -ne $tasks[$i] -and $tasks[$i].IsCompleted) {
                $line = $tasks[$i].Result; $tasks[$i] = $null
                if ($null -eq $line) { $done[$i] = $true } else {
                    Log $line; $lastOut = $cmdClock.Elapsed
                    if ($Label) { Note-Failure $line }
                }
            }
        }
        if (($cmdClock.Elapsed - $lastOut).TotalSeconds -ge 15) {
            Write-Host ("   ... still running ({0:mm\:ss} on this command, total {1})" -f $cmdClock.Elapsed, (Elapsed)) -ForegroundColor DarkGray
            $lastOut = $cmdClock.Elapsed
        }
    }
    $proc.WaitForExit()
    $code = $proc.ExitCode
    Log ("[{0}] < exit {1} after {2:mm\:ss}" -f (Elapsed), $code, $cmdClock.Elapsed)
    return $code
}

function Invoke-Capture([string]$Exe, [string[]]$Arguments) {
    $prev = $ErrorActionPreference; $ErrorActionPreference = 'Continue'
    try {
        $out = (& $Exe @Arguments 2>&1 | ForEach-Object { "$_" }) -join "`n"
        return [pscustomobject]@{ Code = $LASTEXITCODE; Out = $out.Trim() }
    } finally { $ErrorActionPreference = $prev }
}

# ---------------- environment isolation ----------------
# Never use [Environment]::SetEnvironmentVariable(name, $null): on pwsh 7.5+ that creates an EMPTY
# variable (the old PGPORT="" failure). Remove-Item Env: truly deletes it.
function Remove-EnvVar([string]$Name) { Remove-Item -LiteralPath "Env:$Name" -ErrorAction SilentlyContinue }
function Set-EnvVar([string]$Name, $Value) { if ($null -eq $Value -or "$Value" -eq '') { Remove-EnvVar $Name } else { Set-Item -LiteralPath "Env:$Name" -Value "$Value" } }
$EnvNames = @(@(Get-ChildItem Env: | Where-Object { $_.Name -like 'PG*' } | ForEach-Object Name) + @('DATABASE_URL', 'TEST_DATABASE_URL') | Sort-Object -Unique)
$SavedEnv = @{}
foreach ($n in $EnvNames) { $SavedEnv[$n] = [Environment]::GetEnvironmentVariable($n, 'Process'); Remove-EnvVar $n }
function Restore-Env {
    foreach ($n in @(Get-ChildItem Env: | Where-Object { $_.Name -like 'PG*' } | ForEach-Object Name)) { Remove-EnvVar $n }
    foreach ($n in @('DATABASE_URL', 'TEST_DATABASE_URL')) { Remove-EnvVar $n }
    foreach ($n in $SavedEnv.Keys) { Set-EnvVar $n $SavedEnv[$n] }
}

# ---------------- PostgreSQL helpers ----------------
function Find-PgBin([string]$Major, [string]$Explicit) {
    $cands = @()
    if ($Explicit) { $cands += $Explicit }
    foreach ($pf in @($env:ProgramFiles, $env:ProgramW6432) | Where-Object { $_ }) { $cands += (Join-Path $pf "PostgreSQL\$Major\bin") }
    if ($env:LOCALAPPDATA) { $cands += (Join-Path $env:LOCALAPPDATA "TransEV-CoW-C1-PG$Major-TestTools\pg$Major\pgsql\bin") }
    foreach ($d in ($cands | Select-Object -Unique)) {
        $missing = @('postgres.exe', 'initdb.exe', 'pg_ctl.exe', 'psql.exe') | Where-Object { -not (Test-Path -LiteralPath (Exe $d $_) -PathType Leaf) }
        if ($missing) { continue }
        $v = Invoke-Capture (Exe $d 'postgres.exe') @('--version')
        if ($v.Code -eq 0 -and $v.Out -match "PostgreSQL\) $Major\.") { return $d }
    }
    return $null
}
function Get-FreePort {
    $l = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0); $l.Start()
    try { return ([Net.IPEndPoint]$l.LocalEndpoint).Port } finally { $l.Stop() }
}

$Results = [ordered]@{}
$overall = $true
try {
    Log "TransEV PostgreSQL test run $Stamp"
    Log "Repository: $RepoRoot"
    $head = Invoke-Capture 'git' @('-C', $RepoRoot, 'log', '-1', '--format=%h %s')
    $branch = Invoke-Capture 'git' @('-C', $RepoRoot, 'rev-parse', '--abbrev-ref', 'HEAD')
    Log "Commit: $($head.Out)  (branch $($branch.Out))"
    Log "Packages: $($Packages -join ' ')$(if ($Run) { "  -run $Run" })"
    Log "Log file: $LogFile"

    if (-not $SkipChecks) {
        Step 'Source checks (gofmt, go vet, go build, docs, OpenAPI parity, diff check)'
        # gofmt only the Go files this branch changes compared with origin/main (main has a few
        # older unformatted files that are not this branch's business).
        $changed = Invoke-Capture 'git' @('-C', $RepoRoot, 'diff', '--name-only', '--diff-filter=ACMR', 'origin/main')
        $untracked = Invoke-Capture 'git' @('-C', $RepoRoot, 'ls-files', '--others', '--exclude-standard')
        if ($changed.Code -ne 0) { Bad "git diff against origin/main failed (run git fetch origin first): $($changed.Out)" }
        $goFiles = @(@(($changed.Out + "`n" + $untracked.Out) -split "`n") | Where-Object { $_.Trim() -like '*.go' } | Sort-Object -Unique | ForEach-Object { Join-Path $RepoRoot $_.Trim() } | Where-Object { Test-Path -LiteralPath $_ })
        Log "gofmt: checking $($goFiles.Count) Go files changed against origin/main"
        # A Windows checkout has CRLF line endings, which gofmt always reports. Check LF copies
        # in a temp folder instead, so only real formatting problems are reported.
        $fmtDir = Join-Path ([IO.Path]::GetTempPath()) "transev-gofmt-$Stamp"
        New-Item -ItemType Directory -Path $fmtDir -Force | Out-Null
        $fmtMap = @{}
        $i = 0
        foreach ($f in $goFiles) {
            $i++
            $copy = Join-Path $fmtDir ("{0:d4}_{1}" -f $i, [IO.Path]::GetFileName($f))
            [IO.File]::WriteAllText($copy, ([IO.File]::ReadAllText($f) -replace "`r`n", "`n"), [Text.UTF8Encoding]::new($false))
            $fmtMap[$copy] = $f
        }
        $fmt = if ($goFiles.Count -gt 0) { Invoke-Capture 'gofmt' (@('-l') + @($fmtMap.Keys)) } else { [pscustomobject]@{ Code = 0; Out = '' } }
        if ($fmt.Out) { $fmt.Out = (@($fmt.Out -split "`n" | ForEach-Object { $k = $_.Trim(); if ($fmtMap.ContainsKey($k)) { $fmtMap[$k] } else { $k } }) -join "`n") }
        Remove-Item -LiteralPath $fmtDir -Recurse -Force -ErrorAction SilentlyContinue
        if ($fmt.Code -ne 0 -or $fmt.Out) { Bad "gofmt: files need formatting:`n$($fmt.Out)"; $Results['gofmt'] = 'FAIL'; $script:FailLines.Add("gofmt: $($fmt.Out)") } else { Good 'gofmt: clean'; $Results['gofmt'] = 'PASS' }
        $checks = [ordered]@{
            'go vet'          = @('go', @('vet', './...'))
            'go build'        = @('go', @('build', './...'))
            'OpenAPI parity'  = @('go', @('test', './src/routes', '-run', 'TestOpenAPIContractMatchesRuntimeRoutesAndServesUI', '-count=1'))
            'docs verifier'   = @('pwsh', @('-NoProfile', '-File', (Join-Path $RepoRoot 'scripts/verify-docs.ps1')))
            'git diff --check' = @('git', @('-C', $RepoRoot, 'diff', '--check'))
        }
        foreach ($name in $checks.Keys) {
            $c = $checks[$name]
            $code = Invoke-Logged $c[0] $c[1] $name
            if ($code -eq 0) { Good "${name}: PASS"; $Results[$name] = 'PASS' } else { Bad "${name}: FAIL"; $Results[$name] = 'FAIL'; $script:FailLines.Add("$name failed (exit $code)") }
        }
    }

    New-Item -ItemType Directory -Path $RunDir -Force | Out-Null
    $ranAny = $false
    foreach ($V in $PgVersions) {
        $explicit = if ($V -eq '19') { $Pg19Bin } else { $Pg17Bin }
        $bin = Find-PgBin $V $explicit
        if (-not $bin) { Bad "PostgreSQL $V binaries not found (pass -Pg${V}Bin <folder>)."; $Results["PG$V tests"] = 'NOT_FOUND'; continue }
        $ranAny = $true
        Step "PostgreSQL ${V}: new throwaway cluster, go test $($Packages -join ' '), then delete"
        $pgDir = Join-Path $RunDir "pg$V"; New-Item -ItemType Directory -Path $pgDir | Out-Null
        $data = Join-Path $pgDir 'cluster'; $pglog = Join-Path $pgDir 'postgres.log'; $pwFile = Join-Path $pgDir 'pw.txt'
        $user = "transev_test"; $db = "transev_test_pg$V"
        $pw = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(24)).ToLowerInvariant()
        $Results["PG$V tests"] = 'FAIL'
        try {
            Log "Binaries: $bin ($((Invoke-Capture (Exe $bin 'postgres.exe') @('--version')).Out))"
            Set-Content -LiteralPath $pwFile -Value $pw -NoNewline -Encoding ascii
            $port = Get-FreePort
            Set-EnvVar 'PGPORT' "$port"; Set-EnvVar 'PGHOST' '127.0.0.1'
            $code = Invoke-Logged (Exe $bin 'initdb.exe') @('-D', $data, '-U', $user, '-A', 'scram-sha-256', "--pwfile=$pwFile", '-E', 'UTF8', '--no-instructions') ''
            if ($code -ne 0) { throw 'initdb failed' }
            Remove-Item -LiteralPath $pwFile -Force
            # pg_ctl start is not piped: on Windows a piped pg_ctl can hang because postgres inherits the pipe.
            $sockOpt = if ($IsWindows) { '' } else { " -c unix_socket_directories=$pgDir" }
            Log "[$(Elapsed)] > pg_ctl start on 127.0.0.1:$port"
            & (Exe $bin 'pg_ctl.exe') -D $data -l $pglog -o "-c listen_addresses=127.0.0.1 -p $port -c fsync=off$sockOpt" -w -t 60 start
            if ($LASTEXITCODE -ne 0) { Log (Get-Content -LiteralPath $pglog -Raw -ErrorAction SilentlyContinue); throw 'pg_ctl start failed' }
            Set-EnvVar 'PGPASSWORD' $pw
            Set-EnvVar 'PGPASSFILE' (Join-Path $pgDir 'no-such-pgpass')
            $create = Invoke-Capture (Exe $bin 'psql.exe') @('-X', '-h', '127.0.0.1', '-p', "$port", '-U', $user, '-d', 'postgres', '-v', 'ON_ERROR_STOP=1', '-Atq', '-c', "CREATE DATABASE $db")
            if ($create.Code -ne 0) { throw "create database failed: $($create.Out)" }
            Good "PG$V cluster up on 127.0.0.1:$port, empty database $db"
            $env:TEST_DATABASE_URL = "postgresql://${user}:${pw}@127.0.0.1:${port}/${db}?sslmode=disable"
            $goArgs = @('test', '-p', '1', '-count=1') + $Packages
            if ($Run) { $goArgs += @('-run', $Run) }
            Log "[$(Elapsed)] Running tests on PG$V (the full suite takes several minutes; output streams below)"
            $code = Invoke-Logged 'go' $goArgs "PG$V"
            if ($code -eq 0) { $Results["PG$V tests"] = 'PASS'; Good "PG$V tests: PASS" } else { Bad "PG$V tests: FAIL"; $script:FailLines.Add("(above: PostgreSQL $V)") }
        } catch {
            Bad "PG$V setup error: $($_.Exception.Message)"
            $script:FailLines.Add("PG$V setup error: $($_.Exception.Message)")
        } finally {
            foreach ($n in @('TEST_DATABASE_URL', 'PGPASSWORD', 'PGPASSFILE')) { Remove-EnvVar $n }
            $pw = $null
            if (Test-Path -LiteralPath $pwFile) { Remove-Item -LiteralPath $pwFile -Force -ErrorAction SilentlyContinue }
            if (Test-Path -LiteralPath (Join-Path $data 'PG_VERSION')) {
                Log "[$(Elapsed)] Stopping PG$V cluster"
                $st = Invoke-Capture (Exe $bin 'pg_ctl.exe') @('-D', $data, 'status')
                if ($st.Code -eq 0) { $sp = Invoke-Capture (Exe $bin 'pg_ctl.exe') @('-D', $data, '-m', 'fast', '-w', '-t', '60', 'stop'); Log $sp.Out }
            }
            Remove-EnvVar 'PGPORT'; Remove-EnvVar 'PGHOST'
            if (-not $KeepClusters) { Remove-Item -LiteralPath $pgDir -Recurse -Force -ErrorAction SilentlyContinue; Log "Deleted $pgDir" }
        }
    }
    if (-not $ranAny) { Bad 'No PostgreSQL 19 or 17 binaries found. Pass -Pg19Bin / -Pg17Bin.' }
} catch {
    Bad "ERROR: $($_.Exception.Message)"
    $Results['script'] = 'FAIL'
} finally {
    if (-not $KeepClusters -and (Test-Path -LiteralPath $RunDir)) { Remove-Item -LiteralPath $RunDir -Recurse -Force -ErrorAction SilentlyContinue }
    Restore-Env
}

Step 'Summary'
foreach ($k in $Results.Keys) {
    $line = '{0,-20} {1}' -f $k, $Results[$k]
    if ($Results[$k] -eq 'PASS') { Good $line } else { Bad $line; $overall = $false }
}
if ($Results.Count -eq 0) { $overall = $false }
if ($script:FailLines.Count -gt 0) {
    Write-Host ''
    Write-Host '==== Paste only this block into the chat ====' -ForegroundColor Yellow
    $script:Log.WriteLine('==== Paste only this block into the chat ====')
    foreach ($l in $script:FailLines) { Log $l }
    Write-Host '==== end ====' -ForegroundColor Yellow
    $script:Log.WriteLine('==== end ====')
}
if ($overall) { Good "ALL PASSED in $(Elapsed). Log: $LogFile" } else { Bad "NOT PASSED ($(Elapsed)). Log: $LogFile" }
$script:Log.Close()
exit ([int](-not $overall))
