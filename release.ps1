<#
.SYNOPSIS
  Builds the WaChat installer on this computer. Nothing is committed, tagged or uploaded.

.DESCRIPTION
  Checks the tools, sets the version, runs the tests, builds the Go core, bundles the app with Tauri and
  puts the installer and its SHA-256 checksum in dist\. If anything fails, version changes are undone.

.EXAMPLE
  .\release.ps1                  # build the version already in tauri.conf.json
.EXAMPLE
  .\release.ps1 -Version 1.6.0   # set the version first, then build
.EXAMPLE
  .\release.ps1 -Force           # replace an installer of the same version in dist\
#>
[CmdletBinding()]
param(
    [ValidatePattern('^\d+\.\d+\.\d+$')][string]$Version,
    [switch]$SkipTests,
    [switch]$Force
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$root    = $PSScriptRoot
$core    = Join-Path $root 'core'
$tauri   = Join-Path $root 'app\src-tauri'
$dist    = Join-Path $root 'dist'
$conf    = Join-Path $tauri 'tauri.conf.json'
$toml    = Join-Path $tauri 'Cargo.toml'
$lock    = Join-Path $tauri 'Cargo.lock'
$utf8    = New-Object System.Text.UTF8Encoding($false)
$started = Get-Date

function Write-Step([string]$text) { Write-Host "`n==> $text" -ForegroundColor Cyan }

# Runs a program in a folder and stops the release if it fails.
function Invoke-Tool([string]$dir, [string]$exe, [string[]]$arguments) {
    Push-Location $dir
    try {
        & $exe @arguments
        if ($LASTEXITCODE -ne 0) { throw "$exe $($arguments -join ' ') failed (exit code $LASTEXITCODE)" }
    } finally { Pop-Location }
}

# Replaces the first match only, and leaves the rest of the file (line endings included) alone.
function Set-FileVersion([string]$path, [string]$pattern, [string]$new) {
    $text = [IO.File]::ReadAllText($path)
    $re = [regex]$pattern
    if (-not $re.IsMatch($text)) { throw "No version found in $path" }
    [IO.File]::WriteAllText($path, $re.Replace($text, "`${1}$new`${2}", 1), $utf8)
}

Write-Step 'Checking tools and files'
foreach ($tool in 'go', 'cargo', 'cargo-tauri') {
    if (-not (Get-Command $tool -ErrorAction SilentlyContinue)) {
        $hint = if ($tool -eq 'cargo-tauri') { ' Install it with: cargo install tauri-cli --locked' } else { '' }
        throw "$tool was not found.$hint"
    }
}
# Not in git, and the installer would silently lack transcription without them.
foreach ($file in 'whisper-cli.exe', 'whisper.dll', 'ggml.dll', 'ggml-base.dll', 'ggml-small-q8_0.bin') {
    if (-not (Test-Path (Join-Path $core "whisper\$file"))) { throw "core\whisper\$file is missing" }
}
$release = Join-Path $tauri 'target\release'
$busy = @(Get-Process -Name 'wachat', 'wachat-core' -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and ($_.Path.StartsWith($release, 'OrdinalIgnoreCase') -or $_.Path.StartsWith($core, 'OrdinalIgnoreCase')) })
if ($busy) { throw "WaChat is running from the build folder (process $($busy.Id -join ', ')). Quit it from the tray first." }

$current = ([IO.File]::ReadAllText($conf) | ConvertFrom-Json).version
if (-not $Version) { $Version = $current }
$name   = "WaChat_${Version}_x64-setup.exe"
$target = Join-Path $dist $name
if ((Test-Path $target) -and -not $Force) { throw "dist\$name already exists. Pass a new -Version, or -Force to replace it." }
Write-Host "Version $Version$(if ($Version -ne $current) { " (was $current)" })"

$backup = @{}
foreach ($file in $conf, $toml, $lock) { $backup[$file] = [IO.File]::ReadAllBytes($file) }
$done = $false
try {
    # All three always, so they cannot drift apart.
    Set-FileVersion $conf '("version"\s*:\s*")[^"]+(")' $Version
    Set-FileVersion $toml '(?m)(^version\s*=\s*")[^"]+(")' $Version
    Set-FileVersion $lock '(name = "wachat"\r?\nversion = ")[^"]+(")' $Version

    if ($SkipTests) { Write-Host 'Tests skipped' -ForegroundColor Yellow }
    else {
        Write-Step 'Testing'
        Invoke-Tool $core 'go' @('vet', '.')
        Invoke-Tool $core 'go' @('test', '.')
        if (Get-Command node -ErrorAction SilentlyContinue) {
            foreach ($js in Get-ChildItem (Join-Path $root 'app\ui') -Filter *.js) { Invoke-Tool $root 'node' @('--check', $js.FullName) }
        }
    }

    Write-Step 'Building the core'
    Invoke-Tool $core 'go' @('build', '-trimpath', '-ldflags=-s -w', '-o', 'wachat-core.exe', '.')

    Write-Step 'Building the app and installer (this takes a few minutes)'
    Invoke-Tool $tauri 'cargo' @('tauri', 'build', '--bundles', 'nsis')

    $built = Join-Path $release "bundle\nsis\$name"
    if (-not (Test-Path $built) -or (Get-Item $built).LastWriteTime -lt $started) { throw "Tauri did not produce a new $name" }

    Write-Step 'Collecting'
    New-Item -ItemType Directory -Force $dist | Out-Null
    Copy-Item $built $target -Force
    $hash = (Get-FileHash $target -Algorithm SHA256).Hash.ToLower()
    [IO.File]::WriteAllText("$target.sha256", "$hash  $name`n", $utf8)
    $done = $true
} finally {
    if (-not $done) {
        foreach ($file in $backup.Keys) { [IO.File]::WriteAllBytes($file, $backup[$file]) }
        Write-Host "`nRelease failed; version files were put back." -ForegroundColor Red
    }
}

$took = (Get-Date) - $started
Write-Host "`nDone in $([int][Math]::Floor($took.TotalMinutes)) min $($took.Seconds) s" -ForegroundColor Green
Write-Host "  $target ($([Math]::Round((Get-Item $target).Length / 1MB)) MB)"
Write-Host "  SHA-256 $hash"
