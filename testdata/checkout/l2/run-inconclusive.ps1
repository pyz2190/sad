<#
.SYNOPSIS
US-11 (#16) L2 negative scenario: insufficient evidence -> INCONCLUSIVE.

.DESCRIPTION
Reuses the exact same fixed tests and their execution as run-repro.ps1:
the bad commit 9390f8f48b59d9f79f5d6cbb950dc50084ceb614 and the fixed
commit d26821896b401d8ad912059d9e6d8715464bcdd3, the same pinned test-file
SHA-256 and image digest, the same git archive export, the same throwaway
Docker containers (--pull=never, --network none, linux/amd64, non-root,
read-only /work mount) and the same container command
`go test -count=1 -v ./...`. Nothing about the tests or their execution
changes.

The only difference is the judgment input: before judging, the bad
version's raw output is scanned for the unique, complete
TestChargeRetriesLockContention failure block — exactly one `=== RUN`
line for the target test, exactly one `--- FAIL:
TestChargeRetriesLockContention` line in the whole raw log, and no
other structural result line between them. The boundary lines
(`=== RUN` and `--- FAIL`) are never removal candidates: only lines
strictly between them are. Only inside that confirmed block is the
single output line carrying BOTH `CHECKOUT_LOCK_CONTENTION` and
`committed=0 attempts=1` looked for. Only when exactly one such line
exists is that one line removed, and nothing else. Every other line of
the bad version's output stays in the judgment input, so a resulting
INCONCLUSIVE can only be caused by the missing target assertion. Raw
logs stay unchanged on disk and the filtered input is written to
bad/test.judgment-filtered.log for transparency.

The absence claim is earned, not assumed: the verdict may only be
INCONCLUSIVE when (a) the unique target assertion line was located in
the confirmed failure block and removed, (b) the judgment then found
BOTH markers missing from the filtered target block, and (c) every
other structural check passed. Any structural anomaly (wrong run or
pass counts, an incomplete, unlocatable or non-unique target block —
including a duplicated target `--- FAIL` line, a `--- FAIL` line
carrying the markers (as the boundary line itself, or indented inside
the block) —, 'no tests to run', a failing non-target test,
...) is recorded honestly as INVALID (exit 1) and can never produce
INCONCLUSIVE. If the line cannot be uniquely located (zero or multiple
candidates, or the target block is missing, incomplete or not unique),
nothing is removed, the run records that honestly as INVALID (exit 1),
and it never claims that the negative verification succeeded.

Expected outcome: every structural check still passes (bad commit exits 1
with the single `--- FAIL: TestChargeRetriesLockContention` line, fixed
commit exits 0, regressions pass by name), but the required target
assertion evidence is absent from the judgment input, so the verdict must
be INCONCLUSIVE (exit 2). It must never be PASS.

Preparation failures are recorded, never thrown past the summary: if git or
tar cannot be started, git archive or tar extraction fails, the fixed test
file is missing, or the pinned SHA-256 does not match, that version is
recorded as NOT_RUN in the summary with the concrete reason (including git
or tar not being startable at all), the exit column stays empty (no
container, no exit code) and no test log is written for it. Containers start
only after both versions' preparation passed; the verdict is then INVALID
(exit 1) and the judgment-input filtering is not performed.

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
    # trees and test logs). Existing content is never deleted.
    [string]$RunRoot = (Join-Path $env:TEMP 'checkout-l2-inconclusive')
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
$anomalies = @()
$badFailLine = ''
$targetAssert = 'not verified'
$targetEvidenceAbsent = $false
$markersStillPresent = $false
$markersPartial = $false

function Add-Invalid {
    param([string]$Reason)
    $script:contradictions += $Reason
}

function Add-Inconclusive {
    param([string]$Reason)
    $script:missingEvidence += $Reason
}

# Structural anomalies: the run did not look like the fixed tests executing
# as expected. These are honest INVALID findings, never INCONCLUSIVE evidence.
function Add-Anomaly {
    param([string]$Reason)
    $script:anomalies += $Reason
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
    }
}


# --- 3. One throwaway container per commit -----------------------------------
# Containers start only after the fixed test file matched its pinned SHA-256
# in both commits (any contradiction recorded above skips Docker entirely).

if ($contradictions.Count -eq 0) {
    foreach ($v in $versions) {
        $dir = Join-Path $runDir $v.Name
    $mount = $dir -replace '\\', '/'
    $args = @(
        'run', '--rm',
        '--pull=never',
        '--network', 'none',
        '--platform', 'linux/amd64',
        '--user', '1000:1000',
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
        'go', 'test', '-count=1', '-v', './...'
    )
    $run = Invoke-Process -FileName 'docker' -Arguments $args `
        -StdOutFile (Join-Path $dir 'test.out.log') -StdErrFile (Join-Path $dir 'test.err.log')
    if ($run.StartFailed) {
        Add-Invalid "docker could not be started for the $($v.Name) version: $($run.StdErr)"
        $v.Status = 'NOT_RUN (docker could not be started)'
        continue
    }
        $v.ExitCode = $run.ExitCode
        $v.Lines = @((Get-Lines (Join-Path $dir 'test.out.log')) + (Get-Lines (Join-Path $dir 'test.err.log')))
        $v.DockerStdErr = $run.StdErr
        $v.Status = 'RUN'
    }
}
else {
    Write-Output 'Skipping container runs: preparation failed before Docker (see INVALID reasons below).'
}

# --- 3b. Build the judgment input ----------------------------------------------
# The fixed tests and their execution are unchanged. The only change to the
# judgment input: from the bad version's RAW output, confirm the unique,
# complete TestChargeRetriesLockContention failure block (exactly one
# '=== RUN' line for the target test, exactly one
# '--- FAIL: TestChargeRetriesLockContention' line in the whole raw log, and no
# other structural result line between the two boundary lines), then locate
# strictly between those boundary lines the single line that carries BOTH
# CHECKOUT_LOCK_CONTENTION and committed=0 attempts=1. The boundary lines are
# never removal candidates. Only when exactly one such line exists is that
# one line removed — and nothing else. Every other line of the bad version's
# output (=== RUN, --- FAIL, pass counts, everything else) stays in the
# judgment input. If the block or the line cannot be confirmed uniquely and
# completely, nothing is removed and the run records that honestly; the
# verdict must then not claim that the target assertion evidence is absent.
# Raw logs stay unchanged on disk; the filtered input is written next to them
# for transparency.

$removalConfirmed = $false
$removedLine = ''
$removalNote = 'not performed'
foreach ($v in $versions) {
    if ($null -ne $v['Lines']) {
        if ($v.Name -eq 'bad') {
            # Only the bad version's judgment input drops its target assertion
            # line; everything else is kept, so a resulting INCONCLUSIVE can
            # only be caused by the missing target assertion. The fixed
            # version keeps its full output.
            $raw = @($v.Lines)

            # 1. The target failure block must be unique: exactly one
            #    '=== RUN TestChargeRetriesLockContention' line in the raw log.
            $runIdxs = @()
            for ($i = 0; $i -lt $raw.Count; $i++) {
                if ($raw[$i] -match '^\s*=== RUN\s+TestChargeRetriesLockContention\s*$') {
                    $runIdxs += $i
                }
            }
            if ($runIdxs.Count -ne 1) {
                Add-Invalid ("bad commit: expected exactly one '=== RUN TestChargeRetriesLockContention' line in the raw log, found {0}; the target failure block is not unique and nothing was removed" -f $runIdxs.Count)
                $removalNote = ('failed: {0} === RUN lines for the target test; the failure block is not unique and nothing was removed' -f $runIdxs.Count)
                $v.JudgmentLines = $raw
                continue
            }
            $runIdx = $runIdxs[0]

            # 2. The target failure line must be unique in the whole raw log:
            #    exactly one '--- FAIL: TestChargeRetriesLockContention' line.
            #    A duplicate would make the block boundary ambiguous (e.g. a
            #    duplicated or marker-carrying '--- FAIL' line), so nothing may
            #    be removed and the run records INVALID.
            $failIdxs = @()
            for ($i = 0; $i -lt $raw.Count; $i++) {
                if ($raw[$i] -match '^\s*--- FAIL: TestChargeRetriesLockContention\s') {
                    $failIdxs += $i
                }
            }
            if ($failIdxs.Count -ne 1) {
                Add-Invalid ("bad commit: expected exactly one '--- FAIL: TestChargeRetriesLockContention' line in the raw log, found {0}; the target failure block is not unique and nothing was removed" -f $failIdxs.Count)
                $removalNote = ('failed: {0} ''--- FAIL: TestChargeRetriesLockContention'' lines in the raw log; the failure block is not unique and nothing was removed' -f $failIdxs.Count)
                $v.JudgmentLines = $raw
                continue
            }
            $failIdx = $failIdxs[0]

            # 3. The failure block must be complete: between the '=== RUN' line
            #    and the target '--- FAIL' line no other structural result line
            #    may appear, and the '--- FAIL' line must come after the '=== RUN'
            #    line. Otherwise this is not the failing target test's own output
            #    block and nothing may be removed.
            if ($failIdx -le $runIdx) {
                Add-Invalid 'bad commit: the single --- FAIL: TestChargeRetriesLockContention line does not follow the === RUN TestChargeRetriesLockContention line; the target failure block is not complete and nothing was removed'
                $removalNote = 'failed: the target --- FAIL line does not follow the target === RUN line; nothing removed'
                $v.JudgmentLines = $raw
                continue
            }
            $blockComplete = $true
            for ($i = $runIdx + 1; $i -lt $failIdx; $i++) {
                # Leading whitespace is recognized: go test indents subtest
                # result lines (e.g. '    --- FAIL: TestX/sub'), and an
                # indented structural result line must never be mistaken for
                # a removable assertion line.
                if ($raw[$i] -match '^\s*(=== RUN|--- PASS|--- FAIL|PASS|FAIL|ok)\b') {
                    $blockComplete = $false
                    break
                }
            }
            if (-not $blockComplete) {
                Add-Invalid 'bad commit: a structural result line appears between the === RUN and the --- FAIL: TestChargeRetriesLockContention lines; the target failure block is not complete and nothing was removed'
                $removalNote = 'failed: a structural result line appears inside the target failure block; nothing removed'
                $v.JudgmentLines = $raw
                continue
            }

            # 3b. The target '--- FAIL' boundary line itself must not carry the
            #     target markers. The boundary line is never a removal
            #     candidate, so if it carries both markers the evidence cannot
            #     disappear by deleting an interior line — the markers would
            #     stay in the judgment input and no absence could be earned.
            #     This is rejected BEFORE any filtering so no filtered
            #     judgment log is written for such a run.
            if (($raw[$failIdx] -match [regex]::Escape($targetId)) -and ($raw[$failIdx] -match 'committed=0 attempts=1')) {
                Add-Invalid 'bad commit: the target --- FAIL: TestChargeRetriesLockContention boundary line itself carries both CHECKOUT_LOCK_CONTENTION and committed=0 attempts=1; the boundary line is never a removal candidate and nothing was removed'
                $removalNote = 'failed: the target --- FAIL boundary line carries both markers; nothing removed'
                $v.JudgmentLines = $raw
                continue
            }

            # 4. Strictly between the boundary lines ('=== RUN' and '--- FAIL',
            #    both excluded — the boundaries themselves are never removed),
            #    exactly one line must carry BOTH markers; that is the unique
            #    target assertion line.
            $candidates = @()
            for ($i = $runIdx + 1; $i -lt $failIdx; $i++) {
                if ($raw[$i] -match [regex]::Escape($targetId) -and $raw[$i] -match 'committed=0 attempts=1') {
                    $candidates += $i
                }
            }
            if ($candidates.Count -eq 0) {
                Add-Invalid 'bad commit: no line inside the confirmed TestChargeRetriesLockContention failure block carries both CHECKOUT_LOCK_CONTENTION and committed=0 attempts=1; the judgment input cannot be prepared as specified'
                $removalNote = 'failed: no line carrying both markers in the confirmed target failure block'
                $v.JudgmentLines = $raw
                continue
            }
            if ($candidates.Count -gt 1) {
                Add-Invalid ("bad commit: {0} lines inside the confirmed TestChargeRetriesLockContention failure block carry both CHECKOUT_LOCK_CONTENTION and committed=0 attempts=1; the target assertion line is not unique and nothing was removed" -f $candidates.Count)
                $removalNote = ('failed: {0} candidate lines, not unique; nothing removed' -f $candidates.Count)
                $v.JudgmentLines = $raw
                continue
            }
            $idx = $candidates[0]
            $removedLine = $raw[$idx].Trim()
            $kept = @()
            for ($i = 0; $i -lt $raw.Count; $i++) {
                if ($i -ne $idx) {
                    $kept += $raw[$i]
                }
            }
            $v.JudgmentLines = $kept
            $removalConfirmed = $true
            $removalNote = ('removed exactly 1 line (line {0} of {1}) from the confirmed TestChargeRetriesLockContention failure block (=== RUN at line {2}, --- FAIL at line {3})' -f ($idx + 1), $raw.Count, ($runIdx + 1), ($failIdx + 1))
        }
        else {
            $v.JudgmentLines = $v.Lines
        }
    }
}

if ($removalConfirmed) {
    $targetAssert = "unique target assertion line removed from the judgment input: $removedLine"
    $filteredPath = Join-Path (Join-Path $runDir 'bad') 'test.judgment-filtered.log'
    [System.IO.File]::WriteAllLines($filteredPath, $versions[0].JudgmentLines, (New-Object System.Text.UTF8Encoding($false)))
}

# --- 4. Compare against testdata/checkout/expected.md ------------------------

foreach ($v in $versions) {
    if ($contradictions.Count -gt 0) {
        continue
    }
    $name = $v.Name
    $exit = $v['ExitCode']
    $lines = $v['JudgmentLines']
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
        Add-Anomaly "${name}: go test reported 'no tests to run'"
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
            Add-Anomaly "${name}: expected exactly one '=== RUN $t', found $($ran.Count)"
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
            $blockComplete = $false
            $block = @($lines[$runIdx])
            for ($i = $runIdx + 1; $i -lt $lines.Count; $i++) {
                if ($lines[$i] -match '^\s*--- FAIL: TestChargeRetriesLockContention\s') {
                    $block += $lines[$i]
                    $blockComplete = $true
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
            if (-not $blockComplete) {
                Add-Anomaly 'bad commit: the TestChargeRetriesLockContention output block in the judgment input does not end with its --- FAIL line'
            }
            if (-not $hasId -and -not $hasCounts) {
                # The expected absence finding: earned only because the unique
                # target assertion line was confirmed and removed above; the
                # verdict logic re-checks that before allowing INCONCLUSIVE.
                $targetEvidenceAbsent = $true
                Add-Inconclusive "bad commit: target identifier $targetId not found in the TestChargeRetriesLockContention output block of the judgment input"
                Add-Inconclusive "bad commit: 'committed=0 attempts=1' not found in the TestChargeRetriesLockContention output block of the judgment input"
            }
            elseif ($hasId -and $hasCounts) {
                $markersStillPresent = $true
                $targetAssert = "$targetId and committed=0 attempts=1 are still present in the judgment input block"
            }
            else {
                $markersPartial = $true
                $targetAssert = "only one of $targetId / committed=0 attempts=1 remains in the judgment input block"
            }
            if ($allFail.Count -eq 1) {
                $badFailLine = $allFail[0].Trim()
            }
        }
        else {
            Add-Anomaly "bad commit: could not locate the TestChargeRetriesLockContention output block"
        }
        if ($pass.Count -ne 5) {
            Add-Anomaly "bad commit: expected exactly 5 passing tests besides the target, found $($pass.Count)"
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
            Add-Anomaly "fixed commit: expected all 6 tests passing, found $($pass.Count)"
        }
    }
}

# --- 5. Verdict ---------------------------------------------------------------
# The absence claim is earned, never assumed: INCONCLUSIVE requires ALL of
# (a) the unique target assertion line was confirmed (unique complete failure
# block) and removed, (b) the judgment then found BOTH markers missing from
# the filtered target block, and (c) no structural anomaly anywhere. Any
# contradiction or anomaly, missing removal, or target markers still present
# is recorded honestly as INVALID and never claims the negative verification
# succeeded.

$verdict = $null
$reasons = @()
if ($contradictions.Count -gt 0) {
    $verdict = 'INVALID'
    $reasons = $contradictions
}
elseif ($anomalies.Count -gt 0) {
    $verdict = 'INVALID'
    $reasons = $anomalies
}
elseif ($removalConfirmed -and $targetEvidenceAbsent -and -not $markersStillPresent -and -not $markersPartial) {
    $verdict = 'INCONCLUSIVE'
    $reasons = $missingEvidence
}
else {
    $verdict = 'INVALID'
    if (-not $removalConfirmed) {
        $reasons = @("the target assertion line could not be uniquely located and removed ($removalNote); no absence of evidence is claimed and the negative verification was not performed")
    }
    elseif ($markersStillPresent) {
        $reasons = @("the target markers are still present in the filtered judgment input ($targetAssert); INCONCLUSIVE would not be earned and the negative verification was not performed")
    }
    elseif ($markersPartial) {
        $reasons = @("only one of the two target markers is missing from the filtered judgment input ($targetAssert); the absence is incomplete and the negative verification was not performed")
    }
    else {
        $reasons = @('the judgment did not record the missing target assertion evidence; the negative verification did not produce INCONCLUSIVE')
    }
}

$exitCode = @{ PASS = 0; INVALID = 1; INCONCLUSIVE = 2 }[$verdict]

$summary = @()
$summary += '=== L2 negative scenario: insufficient evidence (judgment input without target assertion) ==='
$summary += "SampleRepo   : $SampleRepo"
$summary += "BadCommit    : $BadSha"
$summary += "FixedCommit  : $FixedSha"
$summary += "TestSha256   : $TestSha256 (pinned; verified in both commits before containers start)"
$summary += "Image        : $Image"
$summary += 'Scenario     : fixed tests and their execution unchanged; the confirmed unique complete TestChargeRetriesLockContention failure block (one === RUN line, ending with its --- FAIL line) must contain exactly one line carrying both CHECKOUT_LOCK_CONTENTION and committed=0 attempts=1; only then is that one line removed from the judgment input, all other judgment input kept; INCONCLUSIVE only when the removal is confirmed, both markers are then missing from the filtered block and no structural anomaly exists'
foreach ($v in $versions) {
    # Status records whether the version ran (RUN) or never reached a
    # container (NOT_RUN plus the concrete preparation failure). Indexer
    # access: ExitCode is absent when container runs were skipped.
    $summary += ("{0,-12} : {1}" -f "$($v.name)Status", $v['Status'])
    $summary += ("{0,-12} : exit={1}" -f "$($v.name)Exit", $v['ExitCode'])
}
$summary += "BadFailLine  : $badFailLine"
$summary += "TargetAssert : $targetAssert"
$summary += "Removal      : $removalNote"
$summary += "RemovedLine  : $removedLine"
$summary += "Verdict      : $verdict"
foreach ($r in $reasons) {
    $summary += "Reason       : $r"
}
$summary += "RunDir       : $runDir"
if (@($versions | Where-Object { $_['Status'] -eq 'RUN' }).Count -gt 0) {
    $summary += "Logs         : $runDir\bad\test.*.log, $runDir\fixed\test.*.log (raw, unchanged)"
}
$summary += "FilteredLog  : $runDir\bad\test.judgment-filtered.log (judgment input; written only when the removal was confirmed)"
$summary += "Summary      : $runDir\summary.txt"
$text = $summary -join [Environment]::NewLine
[System.IO.File]::WriteAllText((Join-Path $runDir 'summary.txt'), $text + [Environment]::NewLine, (New-Object System.Text.UTF8Encoding($false)))
Write-Output $text
exit $exitCode
