<#
.SYNOPSIS
  Publishes the installer that release.ps1 built as a GitHub release.

.DESCRIPTION
  Uploads dist\WaChat_<version>_x64-setup.exe and its checksum to a draft, checks that GitHub received the same
  file, and only then makes the release public. Asks before it uploads anything. It never commits or pushes.

.EXAMPLE
  .\publish.ps1 -DryRun                      # only check and show what would happen
.EXAMPLE
  .\publish.ps1 -Notes "Adds channels"       # publish the current version
.EXAMPLE
  .\publish.ps1 -NotesFile notes.md -Draft   # upload, but leave it as a draft to publish on GitHub yourself
#>
[CmdletBinding()]
param(
    [ValidatePattern('^\d+\.\d+\.\d+$')][string]$Version,
    [string]$Notes,
    [string]$NotesFile,
    [switch]$Draft,
    [switch]$DryRun,
    [switch]$AllowDirty, # publish although the code on GitHub is not what the installer was built from
    [switch]$Yes         # do not ask for confirmation
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repo   = 'BibhasAdh/WaChat' # the app checks this repository for updates
$branch = 'main'
$root   = $PSScriptRoot
$utf8   = New-Object System.Text.UTF8Encoding($false)

function Write-Step([string]$text) { Write-Host "`n==> $text" -ForegroundColor Cyan }

# Runs a program, returns its output and stops if it fails.
function Invoke-Tool([string]$exe, [string[]]$arguments) {
    $output = & $exe @arguments
    if ($LASTEXITCODE -ne 0) { throw "$exe $($arguments -join ' ') failed (exit code $LASTEXITCODE)" }
    return $output
}

Push-Location $root
try {
    Write-Step 'Checking'
    foreach ($tool in 'git', 'gh') {
        if (-not (Get-Command $tool -ErrorAction SilentlyContinue)) { throw "$tool was not found" }
    }
    Invoke-Tool 'gh' @('auth', 'token') | Out-Null # fails when you are not logged in

    if ($Notes -and $NotesFile) { throw 'Use -Notes or -NotesFile, not both' }
    if ($NotesFile) { $Notes = [IO.File]::ReadAllText((Resolve-Path $NotesFile).Path) }
    if (-not $Version) { $Version = ([IO.File]::ReadAllText((Join-Path $root 'app\src-tauri\tauri.conf.json')) | ConvertFrom-Json).version }

    $short = $Version -replace '\.0$', '' # 1.6.0 -> Release_1.6, as in earlier releases
    $tag   = "Release_$short"
    $title = "Stable $short"
    $name  = "WaChat_${Version}_x64-setup.exe"
    $exe   = Join-Path $root "dist\$name"
    $sum   = "$exe.sha256"

    if (-not (Test-Path $exe) -or -not (Test-Path $sum)) { throw "dist\$name or its checksum is missing. Build it first: .\release.ps1 -Version $Version" }
    $hash = (Get-FileHash $exe -Algorithm SHA256).Hash.ToLower()
    if (([IO.File]::ReadAllText($sum) -split '\s+')[0] -ne $hash) { throw "dist\$name does not match its checksum. Build it again." }

    $releases = Invoke-Tool 'gh' @('release', 'list', '-R', $repo, '--limit', '100', '--json', 'tagName,isDraft') | Out-String | ConvertFrom-Json
    foreach ($r in $releases) {
        if ($r.tagName -eq $tag) { throw "$tag already exists on GitHub$(if ($r.isDraft) { ' as a draft; delete or publish it there' })" }
    }
    if (Invoke-Tool 'git' @('ls-remote', '--tags', 'origin', "refs/tags/$tag")) { throw "The tag $tag already exists on GitHub" }

    # The release's source code should be what the installer was built from.
    $problems = @()
    Invoke-Tool 'git' @('fetch', '--quiet', 'origin', $branch) | Out-Null
    $commit = Invoke-Tool 'git' @('rev-parse', 'HEAD')
    $dirty = @(Invoke-Tool 'git' @('status', '--porcelain'))
    if ($dirty) { $problems += "$($dirty.Count) changed or new files are not committed" }
    & git merge-base --is-ancestor HEAD "origin/$branch"
    $pushed = $LASTEXITCODE -eq 0
    if (-not $pushed) { $problems += "your latest commit is not pushed to $branch" }
    $builtAt = (Get-Item $exe).LastWriteTime
    $newer = @(Invoke-Tool 'git' @('ls-files', '--cached', '--others', '--exclude-standard', 'app', 'core') |
        Where-Object { (Test-Path $_) -and (Get-Item $_).LastWriteTime -gt $builtAt })
    if ($newer) { $problems += "$($newer.Count) source files changed after the installer was built, e.g. $($newer[0])" }

    Write-Host "  Repository  $repo"
    Write-Host "  Release     $title (tag $tag on commit $($commit.Substring(0, 7)))"
    Write-Host "  Installer   $name ($([Math]::Round((Get-Item $exe).Length / 1MB)) MB)"
    Write-Host "  SHA-256     $hash"
    Write-Host "  Visible as  $(if ($Draft) { 'draft (only you)' } else { 'latest release; the app will offer it to users' })"
    Write-Host "  Notes       $(if ($Notes) { $Notes.Trim() } else { '(none; add them with -Notes or -NotesFile)' })"
    foreach ($p in $problems) { Write-Host "  Problem     $p" -ForegroundColor Yellow }

    if ($problems -and -not $AllowDirty) {
        throw 'The source on GitHub would not match the installer. Commit, push and rebuild as needed, or pass -AllowDirty.'
    }
    if (-not $pushed) { throw "GitHub cannot tag a commit it does not have. Push to $branch first." }
    if ($DryRun) { Write-Host "`nDry run: nothing was uploaded." -ForegroundColor Green; return }
    if (-not $Yes -and (Read-Host "`nUpload this to GitHub? (y/N)") -notmatch '^(y|yes)$') { Write-Host 'Cancelled.'; return }

    Write-Step 'Uploading as a draft'
    $temp = [IO.Path]::GetTempFileName() # a file, because quotes in notes do not survive the command line
    try {
        [IO.File]::WriteAllText($temp, "$Notes", $utf8)
        Invoke-Tool 'gh' @('release', 'create', $tag, $exe, $sum, '-R', $repo, '--draft', '--target', $commit, '--title', $title, '--notes-file', $temp) | Out-Null
    } finally { Remove-Item $temp -Force }

    Write-Step 'Verifying the upload'
    $made = Invoke-Tool 'gh' @('release', 'view', $tag, '-R', $repo, '--json', 'assets,url') | Out-String | ConvertFrom-Json
    $asset = $made.assets | Where-Object { $_.name -eq $name }
    if (-not $asset -or $asset.digest -ne "sha256:$hash") { throw "GitHub does not have the same installer. The release was left as a draft: $($made.url)" }

    if ($Draft) { Write-Host "`nDraft ready: $($made.url)" -ForegroundColor Green; return }

    Write-Step 'Publishing'
    Invoke-Tool 'gh' @('release', 'edit', $tag, '-R', $repo, '--draft=false', '--latest') | Out-Null
    Write-Host "`nPublished: https://github.com/$repo/releases/tag/$tag" -ForegroundColor Green
} finally { Pop-Location }
