<#
.SYNOPSIS
US-11 (#16) L2 isolated reproduction: normal-reproduction scenario only.

.DESCRIPTION
Reuses the two fixed commits produced by testdata/checkout/generate.ps1
(#9): the bad commit 9390f8f48b59d9f79f5d6cbb950dc50084ceb614 and the fixed
commit d26821896b401d8ad912059d9e6d8715464bcdd3. For each commit the script

  1. verifies the fixed test file SHA-256 in the checked-out tree,
  2. exports exactly the tracked files of that commit via `git archive` into a
     fresh temporary directory (no .git, no credentials, no publish rights),
  3. runs `go test -count=1 -v ./...` once in a throwaway Docker container
     pinned to the preset linux/amd64 golang image by digest, with
     --pull=never, --network none, a non-root user and a read-only mount.

The verdict follows testdata/checkout/expected.md:
  PASS          bad commit exits 1 with exactly one '--- FAIL' line in the
                full output, belonging to TestChargeRetriesLockContention and
                asserting both CHECKOUT_LOCK_CONTENTION and
                committed=0 attempts=1; fixed commit exits 0 with no '--- FAIL'
                line; and the four protective regressions plus ExampleCharge
                each report '--- PASS' by name in both versions.
  INVALID       the evidence contradicts the expectations: missing image,
                test-file hash mismatch, docker failure, build/environment
                error, wrong exit code, wrong failure set or a regression
                identifier appearing where it must not. A version whose
                preparation failed (git archive, tar extraction, missing test
                file or SHA-256 mismatch) never reaches a container: it is
                recorded as NOT_RUN in the summary with the concrete failure
                reason (including git or tar not being startable at all), and
                the run is judged INVALID.
  INCONCLUSIVE  the expectations could not be confirmed, but nothing
                contradicts them either (for example `no tests to run` or
                missing === RUN evidence).

Exit code: 0 = PASS, 1 = INVALID, 2 = INCONCLUSIVE.

The two commits, the fixed test file SHA-256 and the image digest are script
constants; they cannot be overridden from the command line. Containers start
only after the fixed test file SHA-256 matched in both commits. Every run
creates a fresh unique directory under -RunRoot; pre-existing content is never
deleted. The script never writes into the sample repository or the DevContext
worktree; all working data stays under -RunRoot.
#>
[CmdletBinding()]
param(
    # Path to the generated sample repository (from generate.ps1).
    [Parameter(Mandatory = $true)]
    [string]$SampleRepo,
    # Base directory for this run's unique subdirectory (archives, extracted
    # trees and test logs). Existing content is never deleted.
    [string]$RunRoot = (Join-Path $env:TEMP 'checkout-l2-run')
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

# Fixed inputs from #9 and the preset local image. They are intentionally not
# exposed as parameters: a caller cannot point the run at other commits, another
# test file hash or another image digest.
$BadSha = '9390f8f48b59d9f79f5d6cbb950dc50084ceb614'
$FixedSha = 'd26821896b401d8ad912059d9e6d8715464bcdd3'
$Image = 'docker.io/library/golang@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052'
$TestSha256 = '14745e05219f32697afd58f4c23e4f001a366b3f45fde745a0d8a2ffb8966e6b'

$testRel = 'service/payment/charge_test.go'
$testNames = @(
    'TestChargeRetriesLockContention',
    'TestChargeDoesNotRetryNonRetryableError',
    'TestChargeRejectsUnsafePayment',
    'TestChargeRejectsInvalidRequest',
    'TestChargeSucceedsWithoutContention',
    'ExampleCharge'
)
# Regression identifiers that must never appear in a passing run, except the
# single CHECKOUT_LOCK_CONTENTION failure of the bad commit.
$regressionIds = @('CHECKOUT_PROTECTIVE_REGRESSION', 'CHECKOUT_UNSAFE_PAYMENT', 'CHECKOUT_INPUT_BOUNDARY')
$targetId = 'CHECKOUT_LOCK_CONTENTION'

$contradictions = @()
$missingEvidence = @()
$badFailLine = ''
$targetAssert = 'not verified'

function Add-Invalid {
    param([string]$Reason)
    $script:contradictions += $Reason
}

function Add-Inconclusive {
    param([string]$Reason)
    $script:missingEvidence += $Reason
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

# --- 2. Export each commit and verify the fixed test SHA-256 -----------------

# Fresh, unique directory for this run; pre-existing content under -RunRoot is
# never removed.
$runId = 'run-' + (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmss') + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
$runDir = Join-Path $RunRoot $runId
[void](New-Item -ItemType Directory -Path $runDir -Force)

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
        continue
    }
}


# --- 3. One throwaway container per commit -----------------------------------
# Containers start only after the fixed test file matched its pinned SHA-256
# in both commits (any contradiction recorded above skips Docker entirely).
#
# "RUN" is earned per version, never inferred from the docker client exit code
# or from missing `=== RUN` output: a docker client that starts but cannot
# reach the daemon (e.g. DOCKER_HOST pointing at a missing local named pipe)
# also exits 1 without starting any container. For each version the script
# therefore records container-side start evidence:
#   - a per-version --cidfile written by the docker client only once the
#     container exists, and
#   - a first stdout line `DOCKER-START-PROBE-<random token>` that only the
#     started container's `sh -c` can print; the token is unique per version,
#     the probe prints nothing else (never /proc/1/cmdline) and the token is
#     never stored in any file the container mounts, so a complete line equal
#     to the token can only come from the started container's own shell.
# Only when both pieces of evidence are present, and the test command produced
# its own `=== RUN` output, is the version marked RUN with its real container
# exit code. Otherwise it stays NOT_RUN, no container exit code is recorded,
# and the INVALID reason carries the actual docker client error. The fixed test
# command (`go test -count=1 -v ./...`) and the isolation arguments are
# unchanged; the probe only runs `sh -c` around that command.
#
# Once a container did start, the docker client's stderr is no longer a start
# diagnostic: any remaining stderr (e.g. a daemon-side error reported after the
# container exited) is kept in DockerStdErr and judged INVALID in section 4.
# A probe line must be the very first output line and the test output must
# contain `=== RUN` or the probe alone is not treated as proof of a real run.

$containerExitCodes = @{}
$containerRun = $false
if ($contradictions.Count -eq 0) {
    foreach ($v in $versions) {
        $dir = Join-Path $runDir $v.Name
        $mount = $dir -replace '\\', '/'
        $token = [guid]::NewGuid().ToString('N')
        $probeLine = "DOCKER-START-PROBE-$token"
        # The container-side probe prints only this version's unique marker
        # (passed as $0) on its own line; it does not print /proc/1/cmdline.
        # `exec "$@"` then replaces the shell with the unchanged
        # `go test -count=1 -v ./...`. The marker never exists in a file the
        # container mounts and the token is unique per version, so a complete
        # output line equal to the marker can only come from the started
        # container's own shell. The probe line is not test output and is
        # dropped from the judgment input; the raw logs stay as written.
        $probeScript = 'echo "$0"' + "`n" + 'exec "$@"'
        $cidFile = Join-Path $dir 'container.cid'
        $args = @(
            'run', '--rm',
            '--pull=never',
            '--network', 'none',
            '--platform', 'linux/amd64',
            '--user', '1000:1000',
            '--cidfile', $cidFile,
            # NOTE: no --read-only / --tmpfs here: Docker Desktop mounts tmpfs
            # noexec, which breaks fork/exec of the compiled test binary. The
            # container is throwaway (--rm), non-root and network-less, so the
            # writable rootfs carries no state out of the run.
            '-v', "$mount`:/work:ro",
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
        $run = Invoke-Process -FileName 'docker' -Arguments $args `
            -StdOutFile (Join-Path $dir 'test.out.log') -StdErrFile (Join-Path $dir 'test.err.log')
        if ($run.StartFailed) {
            Add-Invalid "docker could not be started for the $($v.Name) version: $($run.StdErr)"
            $v.Status = 'NOT_RUN (docker could not be started)'
            continue
        }
        $outLines = @(Get-Lines (Join-Path $dir 'test.out.log'))
        $errLines = @(Get-Lines (Join-Path $dir 'test.err.log'))
        $clientErr = $run.StdErr.Trim()
        # Container-side start evidence. The probe marker must appear as the
        # very first complete output line (printed by the started container's
        # shell, never present in any mounted file), the cidfile must hold a
        # container ID, and the remaining stdout must carry real `=== RUN`
        # evidence from the test command (the probe alone does not prove that
        # the test command produced its output).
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
        $testLines = @()
        for ($i = 0; $i -lt $outLines.Count; $i++) {
            if ($i -ne $probeIdx) {
                $testLines += $outLines[$i]
            }
        }
        $testLines += $errLines
        $runSeen = (@($testLines | Where-Object { $_ -match '^\s*=== RUN\s' }).Count -gt 0)
        if ($probeSeen -and $cidValid -and $runSeen) {
            # The container was started and the test command produced its own
            # `=== RUN` output. The container's exit code and output are its own
            # result. Only the single probe line is dropped from the judgment
            # input; the raw logs stay as written. The docker client's stderr is
            # kept in DockerStdErr: after a real start any stderr is a
            # daemon/client error reported around the run and is judged INVALID.
            $v.ExitCode = $run.ExitCode
            $v.Lines = $testLines
            $v.DockerStdErr = $run.StdErr
            $v.Status = 'RUN'
            $containerRun = $true
            $containerExitCodes[$v.Name] = $run.ExitCode
        }
        else {
            # Docker client started but no container-side start evidence: the
            # container never ran (or the test command never produced output).
            # No container exit code is recorded; the actual connection/client
            # error is the INVALID reason.
            $evidence = @()
            if ($probeSeen) { $evidence += 'container start probe line seen' } else { $evidence += 'container start probe line missing' }
            if ($cidValid) { $evidence += "cidfile $cid" } else { $evidence += 'cidfile missing or invalid' }
            if ($runSeen) { $evidence += 'test === RUN output seen' } else { $evidence += 'no test === RUN output' }
            $detail = if ($clientErr.Length -gt 0) { $clientErr } else { '(docker client wrote no diagnostic to stderr)' }
            Add-Invalid ("docker did not start a container for the {0} version (Docker client exit {1}, {2}): {3}" -f $v.Name, $run.ExitCode, ($evidence -join ', '), $detail)
            $v.Status = 'NOT_RUN (docker did not start a container)'
            $v.DockerClientExit = $run.ExitCode
            $v.DockerClientErr = $clientErr
        }
    }
}
else {
    Write-Output 'Skipping container runs: preparation failed before Docker (see INVALID reasons below).'
}

# --- 4. Compare against testdata/checkout/expected.md ------------------------

foreach ($v in $versions) {
    if ($contradictions.Count -gt 0) {
        continue
    }
    $name = $v.Name
    $exit = $v['ExitCode']
    $lines = $v['Lines']
    $joined = ($lines -join "`n")

    if ($null -eq $exit) {
        Add-Invalid "docker did not run for the $name version"
        continue
    }
    if ($v.DockerStdErr -and $v.DockerStdErr.Trim().Length -gt 0) {
        Add-Invalid "docker reported an error for the ${name} version: $($v.DockerStdErr.Trim())"
        continue
    }

    # Everything after this point is real go test output.
    if ($joined -match 'no tests to run') {
        Add-Inconclusive "${name}: go test reported 'no tests to run'"
    }
    if ($joined -match '\[build failed\]') {
        Add-Invalid "${name}: build failed inside the container (environment or source error)"
        continue
    }
    if ($joined -notmatch '=== RUN' -and $exit -ne 0) {
        Add-Invalid "${name}: no test ran and the exit code is $exit (environment or build error)"
        continue
    }

    $pass = @()
    $fail = @()
    $results = @{}
    foreach ($t in $testNames) {
        $esc = [regex]::Escape($t)
        $ran = @($lines | Where-Object { $_ -match ('^\s*=== RUN\s+' + $esc + '\s*$') })
        $p = @($lines | Where-Object { $_ -match ('^\s*--- PASS: ' + $esc + '\s') })
        $f = @($lines | Where-Object { $_ -match ('^\s*--- FAIL: ' + $esc + '\s') })
        $results[$t] = @{ Ran = $ran.Count; Pass = $p.Count; Fail = $f.Count }
        if ($ran.Count -ne 1) {
            Add-Inconclusive "${name}: expected exactly one '=== RUN $t', found $($ran.Count)"
        }
        if ($p.Count -gt 1) {
            Add-Invalid "${name}: multiple '--- PASS: $t' lines"
        }
        if ($f.Count -gt 1) {
            Add-Invalid "${name}: multiple '--- FAIL: $t' lines"
        }
        if ($p.Count -gt 0 -and $f.Count -gt 0) {
            Add-Invalid "${name}: $t reported both --- PASS and --- FAIL"
        }
        if ($p.Count -gt 0) { $pass += $t }
        if ($f.Count -gt 0) { $fail += $t }
    }

    # Every '--- FAIL' line in the full output must be accounted for.
    $allFail = @($lines | Where-Object { $_ -match '^\s*--- FAIL:' })

    # The four protective regressions and ExampleCharge must pass by name in
    # both versions (whenever they actually ran).
    $nonTarget = @($testNames | Where-Object { $_ -ne 'TestChargeRetriesLockContention' })
    foreach ($t in $nonTarget) {
        $r = $results[$t]
        if ($r.Ran -eq 1 -and $r.Pass -ne 1) {
            Add-Invalid "${name}: $t ran but did not report exactly one '--- PASS' (found $($r.Pass))"
        }
    }

    foreach ($id in $regressionIds) {
        if ($joined -match [regex]::Escape($id)) {
            Add-Invalid "${name}: regression identifier $id appeared (protective regression failed)"
        }
    }

    if ($name -eq 'bad') {
        if ($exit -ne 1) {
            Add-Invalid "bad commit: go test exit code $exit, want 1"
        }
        if ($allFail.Count -ne 1) {
            Add-Invalid "bad commit: expected exactly one '--- FAIL' line in the full output, found $($allFail.Count)"
        }
        elseif ($allFail[0] -notmatch '^\s*--- FAIL: TestChargeRetriesLockContention\s') {
            Add-Invalid "bad commit: the single '--- FAIL' line does not belong to TestChargeRetriesLockContention: $($allFail[0].Trim())"
        }
        if ($fail.Count -gt 1) {
            Add-Invalid "bad commit: expected a single failing test, got $($fail.Count): $($fail -join ', ')"
        }
        elseif ($fail.Count -eq 1 -and $fail[0] -ne 'TestChargeRetriesLockContention') {
            Add-Invalid "bad commit: unexpected failing test: $($fail -join ', ')"
        }

        # The target test's own output block must contain both the failure
        # identifier and the one-attempt/zero-commit assertion values.
        $runIdx = $null
        for ($i = 0; $i -lt $lines.Count; $i++) {
            if ($lines[$i] -match '^\s*=== RUN\s+TestChargeRetriesLockContention\s*$') {
                $runIdx = $i
                break
            }
        }
        if ($null -ne $runIdx) {
            $block = @($lines[$runIdx])
            for ($i = $runIdx + 1; $i -lt $lines.Count; $i++) {
                if ($lines[$i] -match '^\s*--- FAIL: TestChargeRetriesLockContention\s') {
                    $block += $lines[$i]
                    break
                }
                if ($lines[$i] -match '^(=== RUN|--- PASS|--- FAIL|PASS|FAIL|ok)\b') {
                    break
                }
                $block += $lines[$i]
            }
            $blockJoined = ($block -join "`n")
            $hasId = $blockJoined -match [regex]::Escape($targetId)
            $hasCounts = $blockJoined -match 'committed=0 attempts=1'
            if (-not $hasId) {
                Add-Inconclusive "bad commit: target identifier $targetId not found in the TestChargeRetriesLockContention output block"
            }
            if (-not $hasCounts) {
                Add-Inconclusive "bad commit: 'committed=0 attempts=1' not found in the TestChargeRetriesLockContention output block"
            }
            if ($hasId -and $hasCounts) {
                $targetAssert = "$targetId and committed=0 attempts=1 confirmed in the failing test block"
            }
            if ($allFail.Count -eq 1) {
                $badFailLine = $allFail[0].Trim()
            }
        }
        else {
            Add-Inconclusive "bad commit: could not locate the TestChargeRetriesLockContention output block"
        }
        if ($pass.Count -ne 5) {
            Add-Inconclusive "bad commit: expected exactly 5 passing tests besides the target, found $($pass.Count)"
        }
    }
    else {
        if ($exit -ne 0) {
            Add-Invalid "fixed commit: go test exit code $exit, want 0"
        }
        if ($allFail.Count -gt 0) {
            Add-Invalid "fixed commit: unexpected '--- FAIL' line(s): $($allFail -join ' | ')"
        }
        if ($fail.Count -gt 0) {
            Add-Invalid "fixed commit: unexpected failing test(s): $($fail -join ', ')"
        }
        if ($joined -match [regex]::Escape($targetId)) {
            Add-Invalid "fixed commit: target identifier $targetId must not appear"
        }
        if ($pass.Count -ne 6) {
            Add-Inconclusive "fixed commit: expected all 6 tests passing, found $($pass.Count)"
        }
    }
}

# --- 5. Verdict ---------------------------------------------------------------

$verdict = 'PASS'
$reasons = @('bad commit exits 1 with the single CHECKOUT_LOCK_CONTENTION failure; fixed commit exits 0; all six tests ran in both versions')
if ($contradictions.Count -gt 0) {
    $verdict = 'INVALID'
    $reasons = $contradictions
}
elseif ($missingEvidence.Count -gt 0) {
    $verdict = 'INCONCLUSIVE'
    $reasons = $missingEvidence
}

$exitCode = @{ PASS = 0; INVALID = 1; INCONCLUSIVE = 2 }[$verdict]

$summary = @()
$summary += '=== L2 normal reproduction summary ==='
$summary += "SampleRepo   : $SampleRepo"
$summary += "BadCommit    : $BadSha"
$summary += "FixedCommit  : $FixedSha"
$summary += "TestSha256   : $TestSha256 (pinned; verified in both commits before containers start)"
$summary += "Image        : $Image"
foreach ($v in $versions) {
    # Indexer access: ExitCode is absent when the container never ran (docker
    # did not start, did not reach the daemon, or preparation failed).
    # Status records whether the container started and ran (RUN) or never ran
    # (NOT_RUN plus the concrete reason). The exit column holds only the real
    # container exit code; it stays n/a when no container ran.
    $summary += ("{0,-12} : {1}" -f "$($v.name)Status", $v['Status'])
    if ($v.ContainsKey('ExitCode') -and $null -ne $v['ExitCode']) {
        $summary += ("{0,-12} : exit={1}" -f "$($v.name)Exit", $v['ExitCode'])
    }
    else {
        $summary += ("{0,-12} : exit=n/a" -f "$($v.name)Exit")
    }
    if ($v.ContainsKey('DockerClientErr') -and ($null -ne $v['DockerClientErr']) -and $v['DockerClientErr'].Length -gt 0) {
        # The docker CLI process did run and exited non-zero without starting
        # a container; its exit code and stderr are client diagnostics only,
        # never a container exit code.
        $summary += ("{0,-12} : docker client diagnostic (no container started): Docker client exit {1}: {2}" -f "$($v.name)DockerClient", $v['DockerClientExit'], $v['DockerClientErr'])
    }
}
$summary += "BadFailLine  : $badFailLine"
$summary += "TargetAssert : $targetAssert"
$summary += "Verdict      : $verdict"
foreach ($r in $reasons) {
    $summary += "Reason       : $r"
}
$summary += "RunDir       : $runDir"
if ($containerRun) {
    $summary += "Logs         : $runDir\bad\test.*.log, $runDir\fixed\test.*.log"
}
$summary += "Summary      : $runDir\summary.txt"
$text = $summary -join [Environment]::NewLine
[System.IO.File]::WriteAllText((Join-Path $runDir 'summary.txt'), $text + [Environment]::NewLine, (New-Object System.Text.UTF8Encoding($false)))
Write-Output $text
exit $exitCode
