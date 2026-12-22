<#
.SYNOPSIS
Generates the standalone checkout sample Git repository with the bad and fixed
commits. The target directory must be empty or not exist yet.

.DESCRIPTION
Copies testdata/checkout/fixture into a fresh Git repository with fixed commit
metadata and LF line endings, then creates two commits:
  - bad commit:   service/payment/charge.go is variants/charge_bad.go.txt
  - fixed commit: service/payment/charge.go is variants/charge_fixed.go.txt
The script prints both full commit SHAs and verifies that the fixed tests and
.devcontext/rules.json are byte-identical in both commits. It never touches
the DevContext worktree or its branch.

Every Git child process runs in an isolated environment: GIT_DIR, GIT_WORK_TREE,
GIT_INDEX_FILE and the other inherited GIT_* variables are removed, user and
system Git config are disabled (GIT_CONFIG_NOSYSTEM=1, GIT_CONFIG_GLOBAL and
GIT_CONFIG_SYSTEM point at the null device, GIT_CONFIG_COUNT=0), object format
is fixed to sha1, and hooks, templates and replace objects are disabled.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Target
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$fixture = Join-Path $PSScriptRoot 'fixture'
$testRel = 'service/payment/charge_test.go'
$rulesRel = '.devcontext/rules.json'
$chargeRel = 'service/payment/charge.go'

$commitName = 'DevContext Checkout Fixture'
$commitEmail = 'checkout-fixture@example.invalid'
$commitDate = '2026-01-01T00:00:00Z'

function ConvertTo-GitArg {
    param([string]$Arg)
    if ($Arg -eq '') {
        return '""'
    }
    if ($Arg -notmatch '[\s"]') {
        return $Arg
    }
    $sb = New-Object System.Text.StringBuilder
    [void]$sb.Append('"')
    $backslashes = 0
    foreach ($ch in $Arg.ToCharArray()) {
        if ($ch -eq '\') {
            $backslashes++
        } elseif ($ch -eq '"') {
            [void]$sb.Append('\', ($backslashes * 2) + 1)
            [void]$sb.Append('"')
            $backslashes = 0
        } else {
            if ($backslashes -gt 0) {
                [void]$sb.Append('\', $backslashes)
                $backslashes = 0
            }
            [void]$sb.Append($ch)
        }
    }
    if ($backslashes -gt 0) {
        [void]$sb.Append('\', $backslashes * 2)
    }
    [void]$sb.Append('"')
    return $sb.ToString()
}

# Runs git with a clean environment: no inherited GIT_* repository or config
# variables, no user/system config, no hooks, templates or replace objects.
# Caller GIT_AUTHOR_* / GIT_COMMITTER_* variables are never read or copied;
# fixed identity and date are written only into the commit child process by
# New-SampleCommit. Every Git child process of this script goes through this
# function.
function Invoke-GitRaw {
    param([string]$Repo, [string[]]$GitArgs, [hashtable]$ExtraEnv = @{})
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = 'git'
    $psi.WorkingDirectory = $Repo
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = New-Object System.Text.UTF8Encoding($false)
    $psi.StandardErrorEncoding = New-Object System.Text.UTF8Encoding($false)
    $nullDevice = if ([Environment]::OSVersion.Platform -eq 'Win32NT') { 'NUL' } else { '/dev/null' }
    $envs = $psi.EnvironmentVariables
    foreach ($name in @($envs.Keys)) {
        $envs.Remove([string]$name)
    }
    foreach ($keep in 'PATH', 'SystemRoot', 'TEMP', 'TMP', 'ComSpec', 'WINDIR') {
        $value = [Environment]::GetEnvironmentVariable($keep)
        if ($null -ne $value) {
            $envs[$keep] = $value
        }
    }
    $envs['GIT_CONFIG_NOSYSTEM'] = '1'
    $envs['GIT_CONFIG_GLOBAL'] = $nullDevice
    $envs['GIT_CONFIG_SYSTEM'] = $nullDevice
    $envs['GIT_CONFIG_COUNT'] = '0'
    $envs['GIT_TERMINAL_PROMPT'] = '0'
    $envs['GIT_NO_REPLACE_OBJECTS'] = '1'
    $envs['GIT_ATTR_NOSYSTEM'] = '1'
    $envs['LC_ALL'] = 'C'
    $envs['LANG'] = 'C'
    foreach ($name in @($ExtraEnv.Keys)) {
        $envs[[string]$name] = [string]$ExtraEnv[$name]
    }
    $all = @(
        '-C', $Repo,
        '-c', ('core.hooksPath=' + (Join-Path $Repo '.git/devcontext-no-hooks')),
        '-c', 'init.templateDir=',
        '-c', 'core.autocrlf=false',
        '-c', 'core.eol=lf',
        '-c', 'core.safecrlf=false',
        '-c', 'core.fsmonitor=false',
        '-c', 'core.quotePath=false',
        '-c', 'commit.gpgsign=false',
        '-c', 'tag.gpgsign=false',
        '-c', 'gc.auto=0',
        '-c', 'maintenance.auto=false',
        '-c', 'advice.detachedHead=false'
    ) + $GitArgs
    $psi.Arguments = (($all | ForEach-Object { ConvertTo-GitArg $_ }) -join ' ')
    $p = [System.Diagnostics.Process]::Start($psi)
    $ms = New-Object System.IO.MemoryStream
    $copy = $p.StandardOutput.BaseStream.CopyToAsync($ms)
    $errTask = $p.StandardError.ReadToEndAsync()
    $p.WaitForExit()
    $copy.Wait()
    $err = $errTask.Result
    if ($p.ExitCode -ne 0) {
        throw "git $($GitArgs -join ' ') failed (exit $($p.ExitCode)): $err"
    }
    return ,$ms.ToArray()
}

function Invoke-Git {
    param([string]$Repo, [string[]]$GitArgs, [hashtable]$ExtraEnv = @{})
    $bytes = Invoke-GitRaw $Repo $GitArgs $ExtraEnv
    return ([System.Text.Encoding]::UTF8.GetString($bytes)).Trim()
}

function Get-BytesSha256 {
    param([byte[]]$Bytes)
    $sha = [System.Security.Cryptography.SHA256]::Create()
    try {
        return ([System.BitConverter]::ToString($sha.ComputeHash($Bytes))).Replace('-', '').ToLowerInvariant()
    } finally {
        $sha.Dispose()
    }
}

function Get-FileBytes {
    param([string]$Path)
    return [System.IO.File]::ReadAllBytes($Path)
}

function Get-LfBytes {
    param([byte[]]$Bytes)
    $ms = New-Object System.IO.MemoryStream
    for ($i = 0; $i -lt $Bytes.Length; $i++) {
        if ($Bytes[$i] -eq 13 -and ($i + 1) -lt $Bytes.Length -and $Bytes[$i + 1] -eq 10) {
            continue
        }
        $ms.WriteByte($Bytes[$i])
    }
    return $ms.ToArray()
}

function Copy-FileAsLf {
    param([string]$From, [string]$To)
    $dir = Split-Path -Parent $To
    if (-not (Test-Path -LiteralPath $dir)) {
        [void](New-Item -ItemType Directory -Path $dir -Force)
    }
    [System.IO.File]::WriteAllBytes($To, (Get-LfBytes (Get-FileBytes $From)))
}

function Get-CommitBytes {
    param([string]$Sha, [string]$RelPath)
    return (Invoke-GitRaw $Target @('show', "${Sha}:${RelPath}"))
}

function New-SampleCommit {
    param([string]$Source, [string]$Message)
    Copy-FileAsLf $Source (Join-Path $Target $chargeRel)
    Invoke-Git $Target @('add', '-A') | Out-Null
    # Fixed identity and date go only into this commit child process; the
    # caller's GIT_AUTHOR_* / GIT_COMMITTER_* variables are left untouched.
    $identity = @{
        GIT_AUTHOR_NAME     = $commitName
        GIT_AUTHOR_EMAIL    = $commitEmail
        GIT_AUTHOR_DATE     = $commitDate
        GIT_COMMITTER_NAME  = $commitName
        GIT_COMMITTER_EMAIL = $commitEmail
        GIT_COMMITTER_DATE  = $commitDate
    }
    Invoke-Git $Target @('commit', '-q', '-m', $Message) $identity | Out-Null
    return (Invoke-Git $Target @('rev-parse', 'HEAD'))
}

if (-not (Test-Path -LiteralPath $fixture)) {
    throw "fixture directory missing: $fixture"
}
if (Test-Path -LiteralPath $Target) {
    $existing = @(Get-ChildItem -LiteralPath $Target -Force)
    if ($existing.Count -gt 0) {
        throw "target directory is not empty: $Target"
    }
} else {
    [void](New-Item -ItemType Directory -Path $Target -Force)
}
$Target = (Resolve-Path -LiteralPath $Target).ProviderPath
if (Test-Path -LiteralPath (Join-Path $Target '.git')) {
    throw "target directory is already a Git repository: $Target"
}

# 1. Copy the fixture with LF endings, leaving out variants/.
$fixtureRoot = (Resolve-Path -LiteralPath $fixture).ProviderPath
foreach ($f in Get-ChildItem -LiteralPath $fixtureRoot -Recurse -File -Force) {
    $rel = $f.FullName.Substring($fixtureRoot.Length + 1).Replace('\', '/')
    if ($rel -like 'variants/*') {
        continue
    }
    Copy-FileAsLf $f.FullName (Join-Path $Target $rel)
}

# 2. Initialise the repository with fixed identity, line endings, object format
#    and metadata. User/system config is disabled in Invoke-GitRaw, so settings
#    such as init.defaultBranch, init.templateDir, core.hooksPath, filters or
#    commit signing cannot change the result.
Invoke-Git $Target @('init', '-q', '--object-format=sha1', '-b', 'main') | Out-Null
Invoke-Git $Target @('config', 'user.name', $commitName) | Out-Null
Invoke-Git $Target @('config', 'user.email', $commitEmail) | Out-Null
Invoke-Git $Target @('config', 'commit.gpgsign', 'false') | Out-Null
Invoke-Git $Target @('config', 'core.autocrlf', 'false') | Out-Null
Invoke-Git $Target @('config', 'core.eol', 'lf') | Out-Null
Invoke-Git $Target @('config', 'core.safecrlf', 'false') | Out-Null

# 3. Bad commit, then fixed commit.
$badSha = New-SampleCommit (Join-Path $fixtureRoot 'variants/charge_bad.go.txt') 'checkout: charge retries lock contention'
$fixedSha = New-SampleCommit (Join-Path $fixtureRoot 'variants/charge_fixed.go.txt') 'checkout: retry only retryable payment errors'

# 4. Verify that both commits contain byte-identical fixed tests and rules.
foreach ($rel in @($testRel, $rulesRel)) {
    $a = Get-CommitBytes $badSha $rel
    $b = Get-CommitBytes $fixedSha $rel
    if ($a.Length -ne $b.Length -or (Get-BytesSha256 $a) -ne (Get-BytesSha256 $b)) {
        throw "byte mismatch between commits for ${rel}"
    }
}

# 5. Confirm no CR byte slipped into the working tree and the tree is clean.
$trackedRaw = Invoke-GitRaw $Target @('ls-files', '-z')
$tracked = ([System.Text.Encoding]::UTF8.GetString($trackedRaw)) -split "`0" | Where-Object { $_ -ne '' }
foreach ($rel in $tracked) {
    $raw = Get-FileBytes (Join-Path $Target $rel)
    if ([Array]::IndexOf($raw, [byte]13) -ge 0) {
        throw "CR byte found in tracked file ${rel}"
    }
}
$status = Invoke-Git $Target @('status', '--porcelain')
if ($status -ne '') {
    throw "working tree is not clean after generation: $status"
}

# Emit plain text so callers can read the same fields even when the host enables color.
$testSha = Get-BytesSha256 (Get-FileBytes (Join-Path $Target $testRel))
$rulesSha = Get-BytesSha256 (Get-FileBytes (Join-Path $Target $rulesRel))
"Repository  : $Target"
"BadCommit   : $badSha"
"FixedCommit : $fixedSha"
"TestSha256  : $testSha"
"RulesSha256 : $rulesSha"
