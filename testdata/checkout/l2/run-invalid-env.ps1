<#
.SYNOPSIS
US-11 (#16) L2 negative scenario: damaged container environment -> INVALID.

.DESCRIPTION
Reuses the same fixed inputs and isolation constraints as run-repro.ps1
(bad commit 9390f8f48b59d9f79f5d6cbb950dc50084ceb614, fixed commit
d26821896b401d8ad912059d9e6d8715464bcdd3, pinned fixed-test SHA-256 and
image digest, git archive export without .git, read-only /work mount,
--pull=never, --network none, --platform linux/amd64, --user 1000:1000,
--rm). The fixed tests, the test file and the container command
(`go test -count=1 -v ./...`) are unchanged.

The only difference: an empty directory is mounted READ-ONLY over the
container's Go caches (/tmp/gocache, /tmp/gomodcache, /tmp/gopath), so
`go test` cannot write its build cache and the environment is damaged on
purpose.

Expected outcome: the tests cannot run. The verdict must be INVALID
(exit 1) with the observed environment error as evidence; it must never be
PASS.

Preparation failures are recorded, never thrown past the summary: if git or
tar cannot be started, git archive or tar extraction fails, the fixed test
file is missing, or the pinned SHA-256 does not match, that version is
recorded as NOT_RUN in the summary with the concrete reason (including git
or tar not being startable at all) and no test log is written for it.

"RUN" is earned per version, never inferred from the docker client exit code
or from missing `=== RUN` output: a docker client that starts but cannot
reach the daemon (e.g. DOCKER_HOST pointing at a missing local named pipe)
also exits 1 without starting any container, and a started container can
exit 1 before the first test prints anything (e.g. Go cache/build error).
For each version the script therefore records container-side start evidence:
  - a per-version --cidfile written by the docker client only once the
    container exists, and
  - a first stdout line `DOCKER-START-PROBE-<random token>` that only the
    started container's `sh -c` can print; the token is unique per version,
    the probe prints nothing else and the token is never stored in any file
    the container mounts, so a complete line equal to the token can only
    come from the started container's own shell.
Only when both pieces of evidence are present is the version marked RUN with
its real container exit code. Otherwise it stays NOT_RUN, the container exit
column is `n/a`, and the INVALID reason carries the actual docker connection
error; the docker client exit code is reported only as client diagnostic.
The fixed test command (`go test -count=1 -v ./...`) and the isolation
arguments are unchanged; the probe only runs `sh -c` around that command.
Each version is judged independently: if one version's container ran and the
other version's did not start, the started version keeps RUN and its real
exit code in the exit column while the other stays NOT_RUN with `n/a`.

Verdict rules:
  INVALID       the pinned test SHA-256 check failed, a docker container did
                not start or the docker client reported an error, or a
                version ran no test (`=== RUN` absent) with a non-zero go
                exit code (environment/build error).
  INCONCLUSIVE  the damage did not take effect (a version actually ran
                tests despite the read-only Go cache), or go exited 0
                without running any test: the scenario precondition cannot
                be confirmed. Never PASS.

Exit code: 0 = PASS (never produced by this scenario), 1 = INVALID,
2 = INCONCLUSIVE.

Every run creates a fresh unique directory under -RunRoot; pre-existing
content is never deleted. The script never writes into the sample
repository or the DevContext worktree; all working data stays under
-RunRoot.
#>
[CmdletBinding()]
param(
    # Path to the generated sample repository (from generate.ps1).
    [Parameter(Mandatory = $true)]
    [string]$SampleRepo,
    # Base directory for this run's unique subdirectory (archives, extracted
    # trees, test logs and the summary). Existing content is never deleted.
    [string]$RunRoot = (Join-Path $env:TEMP 'checkout-l2-invalid')
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

# Fixed inputs from #9 and the preset local image. They are intentionally not
# exposed as parameters (same constants as run-repro.ps1).
$BadSha = '9390f8f48b59d9f79f5d6cbb950dc50084ceb614'
$FixedSha = 'd26821896b401d8ad912059d9e6d8715464bcdd3'
$Image = 'docker.io/library/golang@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052'
$TestSha256 = '14745e05219f32697afd58f4c23e4f001a366b3f45fde745a0d8a2ffb8966e6b'

$testRel = 'service/payment/charge_test.go'

$contradictions = @()
$precondition = @()
$judgmentInvalid = @()

function Add-Invalid {
    param([string]$Reason)
    $script:contradictions += $Reason
}

function Add-Precondition {
    param([string]$Reason)
    $script:precondition += $Reason
}

function Add-JudgmentInvalid {
    param([string]$Reason)
    $script:judgmentInvalid += $Reason
}

function ConvertTo-Arg {
    param([string]$Arg)
    if ($Arg -notmatch '[\s"]') {
        return $Arg
    }
    return '"' + ($Arg -replace '"', '\"') + '"'
}

# Runs a process with redirected output captured into memory (git/docker CLI
# plumbing) or into two log files (go test output). Never touches the caller's
# environment.
function Invoke-Process {
    param(
        [string]$FileName,
        [string[]]$Arguments,
        [string]$WorkingDirectory,
        [string]$StdOutFile,
        [string]$StdErrFile
    )
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $FileName
    if ($WorkingDirectory) {
        $psi.WorkingDirectory = $WorkingDirectory
    }
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = New-Object System.Text.UTF8Encoding($false)
    $psi.StandardErrorEncoding = New-Object System.Text.UTF8Encoding($false)
    $psi.Arguments = (($Arguments | ForEach-Object { ConvertTo-Arg $_ }) -join ' ')
    try {
        $p = [System.Diagnostics.Process]::Start($psi)
    }
    catch {
        # The executable could not be started at all (git/tar/docker missing
        # or not launchable). Report it like any other preparation failure so
        # the summary is still written, instead of throwing past it.
        return @{
            ExitCode    = $null
            StdOut      = ''
            StdErr      = ('' + $_.Exception.Message).Trim()
            StartFailed = $true
        }
    }
    $out = New-Object System.IO.MemoryStream
    $copyOut = $p.StandardOutput.BaseStream.CopyToAsync($out)
    $errText = $p.StandardError.ReadToEndAsync()
    $p.WaitForExit()
    $copyOut.Wait()
    $stderr = $errText.Result
    if ($StdOutFile) {
        [System.IO.File]::WriteAllBytes($StdOutFile, $out.ToArray())
    }
    if ($StdErrFile) {
        [System.IO.File]::WriteAllText($StdErrFile, $stderr, (New-Object System.Text.UTF8Encoding($false)))
    }
    return @{
        ExitCode    = $p.ExitCode
        StdOut      = [System.Text.Encoding]::UTF8.GetString($out.ToArray())
        StdErr      = $stderr
        StartFailed = $false
    }
}

function Get-Lines {
    param([string]$Path)
    if (-not (Test-Path -LiteralPath $Path)) {
        return @()
    }
    return @(Get-Content -LiteralPath $Path -Encoding UTF8)
}

# --- 1. Fresh run directory ---------------------------------------------------

$runId = 'run-' + (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmss') + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
$runDir = Join-Path $RunRoot $runId
[void](New-Item -ItemType Directory -Path $runDir -Force)

# --- 2. Export each commit and verify the fixed test SHA-256 ------------------

$versions = @(
    @{ Name = 'bad';   Sha = $BadSha },
    @{ Name = 'fixed'; Sha = $FixedSha }
)

foreach ($v in $versions) {
    # Every version starts as NOT_RUN; it only becomes RUN after its container
    # actually executed. Preparation failures keep NOT_RUN and record the
    # concrete reason in the INVALID verdict and the summary.
    $v.Status = 'NOT_RUN'
    $dir = Join-Path $runDir $v.Name
    [void](New-Item -ItemType Directory -Path $dir -Force)
    $tar = Join-Path $dir 'commit.tar'
    $archive = Invoke-Process -FileName 'git' -Arguments @('-C', $SampleRepo, 'archive', '--format=tar', $v.Sha, '-o', $tar)
    if ($archive.StartFailed) {
        Add-Invalid "git could not be started for the $($v.Name) commit $($v.Sha): $($archive.StdErr)"
        $v.Status = 'NOT_RUN (git archive failed)'
        continue
    }
    if ($archive.ExitCode -ne 0) {
        Add-Invalid "git archive failed for the $($v.Name) commit $($v.Sha) (exit $($archive.ExitCode)): $($archive.StdErr.Trim())"
        $v.Status = 'NOT_RUN (git archive failed)'
        continue
    }
    $untar = Invoke-Process -FileName 'tar' -Arguments @('-xf', $tar, '-C', $dir)
    if ($untar.StartFailed) {
        Add-Invalid "tar could not be started for the $($v.Name) commit $($v.Sha): $($untar.StdErr)"
        $v.Status = 'NOT_RUN (tar extraction failed)'
        continue
    }
    if ($untar.ExitCode -ne 0) {
        Add-Invalid "tar extraction failed for the $($v.Name) commit $($v.Sha) (exit $($untar.ExitCode)): $($untar.StdErr.Trim())"
        $v.Status = 'NOT_RUN (tar extraction failed)'
        continue
    }
    Remove-Item -LiteralPath $tar -Force

    $testFile = Join-Path $dir ($testRel -replace '/', '\')
    if (-not (Test-Path -LiteralPath $testFile -PathType Leaf)) {
        Add-Invalid "$($v.Name) commit $($v.Sha) does not contain $testRel as a regular file"
        $v.Status = "NOT_RUN ($testRel missing)"
        continue
    }
    $hash = (Get-FileHash -LiteralPath $testFile -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($hash -ne $TestSha256.ToLowerInvariant()) {
        Add-Invalid "fixed test SHA-256 mismatch in $($v.Name) commit: got $hash, want $TestSha256"
        $v.Status = 'NOT_RUN (fixed test SHA-256 mismatch)'
    }
}

# --- 3. One throwaway container per commit with an unwritable Go cache --------
# Containers start only after both versions' preparation passed (git archive,
# tar extraction and the pinned SHA-256 check); any preparation failure above
# skips Docker entirely. The empty ro-cache directory is mounted read-only over
# every Go cache location, so `go test` cannot write its build cache.
#
# "RUN" is earned per version from container-side start evidence only (see
# the header): a first stdout line equal to this version's unique probe
# marker, printed by the started container's own shell, plus a --cidfile
# holding a 64-character hex container ID. `=== RUN` is test evidence judged
# in section 4, never a start condition. The docker client's stderr is kept
# as DockerClientErr: before a start it is the connection diagnostic, after a
# real start any stderr is a daemon/client error judged INVALID in section 4.
# Only the single probe line is dropped from the test output; the raw logs
# stay as written.

if ($contradictions.Count -eq 0) {
    $roCache = Join-Path $runDir 'ro-cache'
    [void](New-Item -ItemType Directory -Path $roCache -Force)
    $roMount = $roCache -replace '\\', '/'
    foreach ($v in $versions) {
        $dir = Join-Path $runDir $v.Name
        $mount = $dir -replace '\\', '/'
        $token = [guid]::NewGuid().ToString('N')
        $probeLine = "DOCKER-START-PROBE-$token"
        # The probe prints only this version's unique marker ($0) on its own
        # line; `exec "$@"` then replaces the shell with the unchanged
        # `go test -count=1 -v ./...`.
        $probeScript = 'echo "$0"' + "`n" + 'exec "$@"'
        $cidFile = Join-Path $dir 'container.cid'
        $dockerArgs = @(
            'run', '--rm',
            '--pull=never',
            '--network', 'none',
            '--platform', 'linux/amd64',
            '--user', '1000:1000',
            '--cidfile', $cidFile,
            '-v', "$mount`:/work:ro",
            '-v', "$roMount`:/tmp/gocache:ro",
            '-v', "$roMount`:/tmp/gomodcache:ro",
            '-v', "$roMount`:/tmp/gopath:ro",
            '-w', '/work',
            '-e', 'HOME=/tmp',
            '-e', 'GOCACHE=/tmp/gocache',
            '-e', 'GOMODCACHE=/tmp/gomodcache',
            '-e', 'GOPATH=/tmp/gopath',
            '-e', 'GOTOOLCHAIN=local',
            '-e', 'GOPROXY=off',
            '-e', 'GOWORK=off',
            $Image,
            'sh', '-c', $probeScript, $probeLine,
            'go', 'test', '-count=1', '-v', './...'
        )
        $run = Invoke-Process -FileName 'docker' -Arguments $dockerArgs `
            -StdOutFile (Join-Path $dir 'test.out.log') -StdErrFile (Join-Path $dir 'test.err.log')
        if ($run.StartFailed) {
            Add-Invalid "docker could not be started for the $($v.Name) version: $($run.StdErr)"
            $v.Status = 'NOT_RUN (docker could not be started)'
            continue
        }
        $outLines = @(Get-Lines (Join-Path $dir 'test.out.log'))
        $errLines = @(Get-Lines (Join-Path $dir 'test.err.log'))
        $clientErr = $run.StdErr.Trim()
        $probeIdx = -1
        if ($outLines.Count -gt 0 -and $outLines[0].TrimEnd() -eq $probeLine) {
            $probeIdx = 0
        }
        $probeSeen = ($probeIdx -ge 0)
        $cid = ''
        if (Test-Path -LiteralPath $cidFile -PathType Leaf) {
            $cid = ((Get-Content -LiteralPath $cidFile -Raw -Encoding UTF8) -replace '\s', '')
        }
        $cidValid = ($cid -match '^[0-9a-f]{64}$')
        if ($probeSeen -and $cidValid) {
            # The container was started. Its exit code and output are the
            # container's own result; `=== RUN` presence is left to the test
            # evidence judgment in section 4.
            $lines = @()
            for ($i = 0; $i -lt $outLines.Count; $i++) {
                if ($i -ne $probeIdx) {
                    $lines += $outLines[$i]
                }
            }
            $lines += $errLines
            $v.ExitCode = $run.ExitCode
            $v.Lines = $lines
            $v.DockerStdErr = $run.StdErr
            $v.Status = 'RUN'
        }
        else {
            # Docker client started but no container-side start evidence: the
            # container never ran. No container exit code is recorded; the
            # actual connection/client error is the INVALID reason.
            $evidence = @()
            if ($probeSeen) { $evidence += 'container start probe line seen' } else { $evidence += 'container start probe line missing' }
            if ($cidValid) { $evidence += "cidfile $cid" } else { $evidence += 'cidfile missing or invalid' }
            $detail = if ($clientErr.Length -gt 0) { $clientErr } else { '(docker client wrote no diagnostic to stderr)' }
            Add-Invalid (("docker did not start a container for the {0} version ({1}; docker client diagnostic, no container started: docker client exit {2}): {3}") -f $v.Name, ($evidence -join ', '), $run.ExitCode, $detail)
            $v.Status = 'NOT_RUN (docker did not start a container)'
            $v.DockerClientExit = $run.ExitCode
            $v.DockerClientErr = $clientErr
        }
    }
}
else {
    Write-Output 'Skipping container runs: preparation failed before Docker (see INVALID reasons below).'
}

# --- 4. Judge the damaged-environment evidence --------------------------------

$cacheMarkers = @(
    'failed to initialize build cache',
    'read-only file system',
    'permission denied'
)

foreach ($v in $versions) {
    $name = $v.Name
    if (-not $v.Contains('ExitCode')) {
        # The version never reached a running container (preparation failure
        # or the docker client did not start a container): no container exit
        # code is recorded, the exit column is `n/a` and the concrete reason
        # is in the Status line and the Reason lines.
        $v.Exit = 'n/a'
        $v.RanTests = 'n/a'
        if ($v['Status'] -eq 'NOT_RUN (docker did not start a container)') {
            $v.Damage = 'not started: the docker client did not start a container (see Reason lines)'
        }
        else {
            $v.Damage = 'not run before Docker (see Status and Reason lines)'
        }
        continue
    }
    if ($contradictions.Count -gt 0) {
        # The container actually ran (this version started; another version
        # did not). Keep the real container exit code in the exit column, but
        # no evidence is evaluated.
        $v.Exit = $v['ExitCode']
        $v.Damage = 'container ran, but the evidence was not evaluated (see Reason lines)'
        $v.RanTests = 'n/a'
        continue
    }
    $exit = $v['ExitCode']
    $lines = $v['Lines']
    $v.Exit = $exit

    if ($null -ne $v['DockerStdErr'] -and $v['DockerStdErr'].Trim().Length -gt 0) {
        $v.RanTests = 'n/a (error before any test output)'
        $v.Damage = "container error: $($v.DockerStdErr.Trim())"
        Add-JudgmentInvalid "${name}: container reported an error: $($v.DockerStdErr.Trim())"
        continue
    }

    $ran = @($lines | Where-Object { $_ -match '^\s*=== RUN\b' }).Count
    $v.RanTests = $ran
    if ($ran -gt 0) {
        # The damage did not take effect: tests ran despite the read-only
        # cache. The scenario precondition cannot be confirmed, and this
        # verdict must never be PASS.
        $v.Damage = 'not confirmed: tests ran despite the read-only Go cache'
        Add-Precondition "${name}: $ran '=== RUN' line(s) found; the read-only Go cache did not prevent test execution"
        continue
    }

    if ($exit -eq 0) {
        $v.Damage = 'not confirmed: go exited 0 without running any test'
        Add-Precondition "${name}: go test exited 0 without running any test (no '=== RUN' line)"
        continue
    }

    # Non-zero exit with no test executed: environment/build error.
    $evidence = @($lines | Where-Object {
            $line = $_
            @($cacheMarkers | Where-Object { $line -match [regex]::Escape($_) }).Count -gt 0
        })
    if ($evidence.Count -gt 0) {
        $v.Damage = 'confirmed: ' + ($evidence[0].Trim())
        Add-JudgmentInvalid "${name}: go test exited $exit without running any test; cache/environment error: $($evidence[0].Trim())"
    }
    else {
        $v.Damage = "confirmed: exit $exit with no '=== RUN' line (no cache-error marker matched)"
        Add-JudgmentInvalid "${name}: go test exited $exit without running any test and no '=== RUN' line (environment or build error)"
    }
}

# --- 5. Verdict ----------------------------------------------------------------
# A damaged environment contradicts the normal-reproduction expectations, so
# the only reachable verdicts are INVALID and INCONCLUSIVE; never PASS.

if ($contradictions.Count -gt 0) {
    $verdict = 'INVALID'
    $reasons = $contradictions
}
elseif ($precondition.Count -gt 0) {
    $verdict = 'INCONCLUSIVE'
    $reasons = $precondition
}
elseif ($judgmentInvalid.Count -gt 0) {
    $verdict = 'INVALID'
    $reasons = $judgmentInvalid
}
else {
    $verdict = 'INVALID'
    $reasons = @('both versions failed to run any test with a non-zero go exit code after the Go cache was made read-only')
}

$exitCode = @{ PASS = 0; INVALID = 1; INCONCLUSIVE = 2 }[$verdict]

$summary = @()
$summary += '=== L2 negative scenario: damaged container environment ==='
$summary += "SampleRepo   : $SampleRepo"
$summary += "BadCommit    : $BadSha"
$summary += "FixedCommit  : $FixedSha"
$summary += "TestSha256   : $TestSha256 (pinned; verified in both commits before containers start)"
$summary += "Image        : $Image"
$summary += 'Damage       : empty directory mounted read-only over /tmp/gocache, /tmp/gomodcache and /tmp/gopath'
foreach ($v in $versions) {
    # Status records whether the version ran (RUN) or never reached a
    # container (NOT_RUN plus the concrete preparation failure).
    $summary += ("{0,-12} : {1}" -f "$($v.name)Status", $v['Status'])
    $summary += (("{0,-12} : exit={1}; ranTests={2}; {3}" -f "$($v.name)Exit", $v['Exit'], $v['RanTests'], $v['Damage']))
}
$summary += "Verdict      : $verdict"
foreach ($r in $reasons) {
    $summary += "Reason       : $r"
}
$summary += "RunDir       : $runDir"
if (@($versions | Where-Object { $_['Status'] -eq 'RUN' }).Count -gt 0) {
    $summary += "Logs         : $runDir\bad\test.*.log, $runDir\fixed\test.*.log"
}
foreach ($v in $versions) {
    if ($v.Contains('DockerClientErr')) {
        # The docker client started but no container started: its exit code
        # and stderr are client diagnostics only, never a container result.
        $diag = if ($v.DockerClientErr.Length -gt 0) { $v.DockerClientErr } else { '(docker client wrote no diagnostic to stderr)' }
        $summary += ("{0,-20} : exit={1}; {2}" -f "$($v.name)DockerClient", $v.DockerClientExit, $diag)
    }
}
$summary += "Summary      : $runDir\summary.txt"
$text = $summary -join [Environment]::NewLine
[System.IO.File]::WriteAllText((Join-Path $runDir 'summary.txt'), $text + [Environment]::NewLine, (New-Object System.Text.UTF8Encoding($false)))
Write-Output $text
exit $exitCode
