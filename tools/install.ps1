# Install swr-mirror on Windows.
#
#   irm https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/install.ps1 | iex
#
# Downloads from the China mirror registry first and falls back to GitHub Releases; verifies sha256.
# Installs to %LOCALAPPDATA%\Programs\swr-mirror and adds it to the user PATH (no admin rights needed).
# Environment variables: SWR_MIRROR_VERSION (e.g. 1.1.0), SWR_MIRROR (<registry>/<namespace>).
# Requires Windows 10 1803+ (ships curl.exe).
#
# NOTE: keep this file ASCII-only. Windows PowerShell 5.1 reads BOM-less UTF-8 scripts in the
# system code page, and `irm | iex` may decode as ISO-8859-1, so non-ASCII text breaks parsing.

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$Repo = if ($env:SWR_MIRROR_REPO) { $env:SWR_MIRROR_REPO } else { 'sreyun/docker-registry-mirrors' }
$Mirror = if ($env:SWR_MIRROR -and $env:SWR_MIRROR -ne 'huawei') { $env:SWR_MIRROR } else { 'swr.cn-east-3.myhuaweicloud.com/sreyun' }
$InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\swr-mirror'

function Info($msg) { Write-Host "==> $msg" }
if (-not (Get-Command curl.exe -ErrorAction SilentlyContinue)) { throw 'curl.exe not found (included in Windows 10 1803 and later)' }

# Use curl.exe: Invoke-WebRequest in PowerShell 5.1 handles auth headers on redirects unreliably.
function Get-Text([string]$Url, [string[]]$Headers = @()) {
  $curlArgs = @('-fsS', '--max-time', '20')
  foreach ($h in $Headers) { $curlArgs += @('-H', $h) }
  $out = & curl.exe @curlArgs $Url 2>$null
  if ($LASTEXITCODE -ne 0) { return $null }
  return ($out -join "`n")
}

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { 'arm64' } else { 'amd64' }

$version = "$env:SWR_MIRROR_VERSION".TrimStart('v')
if (-not $version) {
  $j = Get-Text "https://data.jsdelivr.com/v1/packages/gh/$Repo/resolved?specifier=latest"
  if ($j) { $version = ($j | ConvertFrom-Json).version }
  if (-not $version) {
    $j = Get-Text "https://api.github.com/repos/$Repo/releases/latest" @('User-Agent: swr-mirror-installer')
    if ($j) { $version = (($j | ConvertFrom-Json).tag_name).TrimStart('v') }
  }
  if (-not $version) { throw 'Could not determine the latest version; set $env:SWR_MIRROR_VERSION' }
}
if ($version -notmatch '^\d+\.\d+\.\d+([.-][A-Za-z0-9.]+)?$') { throw "Invalid version: $version" }

$registry, $ns = $Mirror.Split('/', 2)
$repoPath = "$ns/files/github.com/$($Repo.ToLower())"
$script:token = $null

# Download a release asset from the mirror: anonymous token (standard registry flow) -> manifest -> file layer.
function Get-FromMirror([string]$Name, [string]$Out) {
  $tag = "v${version}__$Name"
  if (-not $script:token) {
    $hdr = (& curl.exe -sI --max-time 20 "https://$registry/v2/$repoPath/manifests/$tag") -join "`n"
    if ($hdr -notmatch 'realm="([^"]+)"') { return $false }
    $realm = $Matches[1]
    $service = if ($hdr -match 'service="([^"]+)"') { $Matches[1] } else { '' }
    $t = Get-Text "${realm}?service=$service&scope=repository:${repoPath}:pull"
    if (-not $t) { return $false }
    $o = $t | ConvertFrom-Json
    $script:token = if ($o.token) { $o.token } else { $o.access_token }
    if (-not $script:token) { return $false }
  }
  $auth = "Authorization: Bearer $script:token"
  $m = Get-Text "https://$registry/v2/$repoPath/manifests/$tag" @($auth, 'Accept: application/vnd.oci.image.manifest.v1+json')
  if (-not $m) { return $false }
  $layer = ($m | ConvertFrom-Json).layers | Where-Object { $_.mediaType -eq 'application/octet-stream' } | Select-Object -First 1
  if (-not $layer -or $layer.digest -notmatch '^sha256:[a-f0-9]{64}$') { return $false }
  & curl.exe -fsSL --retry 3 -H $auth -o $Out "https://$registry/v2/$repoPath/blobs/$($layer.digest)"
  if ($LASTEXITCODE -ne 0) { return $false }
  return ((Get-FileHash $Out -Algorithm SHA256).Hash.ToLower() -eq $layer.digest.Substring(7))
}

function Get-Asset([string]$Name, [string]$Out) {
  if (Get-FromMirror $Name $Out) { return }
  Info "$Name is not on the mirror yet, downloading from GitHub"
  & curl.exe -fL --retry 3 -o $Out "https://github.com/$Repo/releases/download/v$version/$Name"
  if ($LASTEXITCODE -ne 0) { throw "Download failed: $Name" }
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("swr-mirror-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  $zip = "swr-mirror_${version}_windows_$arch.zip"
  Info "Downloading swr-mirror $version (windows/$arch)"
  Get-Asset 'checksums.txt' (Join-Path $tmp 'checksums.txt')
  Get-Asset $zip (Join-Path $tmp $zip)
  $want = Get-Content (Join-Path $tmp 'checksums.txt') |
    Where-Object { ($_ -split '\s+')[1] -eq $zip } | ForEach-Object { ($_ -split '\s+')[0] } | Select-Object -First 1
  $got = (Get-FileHash (Join-Path $tmp $zip) -Algorithm SHA256).Hash.ToLower()
  if (-not $want -or $got -ne $want) { throw "sha256 mismatch: $zip" }

  Expand-Archive (Join-Path $tmp $zip) -DestinationPath (Join-Path $tmp 'x') -Force
  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  Copy-Item (Join-Path $tmp 'x\swr-mirror.exe') (Join-Path $InstallDir 'swr-mirror.exe') -Force
  Info "Installed to $InstallDir\swr-mirror.exe"

  $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (($userPath -split ';') -notcontains $InstallDir) {
    $newPath = if ($userPath) { "$userPath;$InstallDir" } else { $InstallDir }
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    $env:Path = "$env:Path;$InstallDir"
    Info 'Added to the user PATH (takes effect in new terminals)'
  }
  & (Join-Path $InstallDir 'swr-mirror.exe') version
} finally {
  Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
