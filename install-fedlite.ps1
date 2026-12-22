# FEDERaiDE-Lite Windows Installer
$ErrorActionPreference = "Stop"

$repo = "ROCK-LAB-PRIVATE-LIMITED/federaide-lite"
$releaseApi = "https://api.github.com/repos/$repo/releases/latest"
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$release = Invoke-RestMethod -Uri $releaseApi -UseBasicParsing
$releaseTag = $release.tag_name
if ($releaseTag -notmatch '\A[a-zA-Z0-9._+-]+\z') {
    throw "Invalid fedlite release tag."
}
$asset = "fedlite-$releaseTag.exe"
if ($release.assets.name -notcontains $asset) {
    # Older releases used the unversioned asset name.
    $asset = "fedlite.exe"
    if ($release.assets.name -notcontains $asset) {
        throw "No fedlite $releaseTag download for Windows (amd64)."
    }
}
$url = "https://github.com/$repo/releases/download/$releaseTag/$asset"

# 1. Target directory inside user LocalAppData
$installDir = Join-Path $env:LOCALAPPDATA "fedlite"
if (-not (Test-Path $installDir)) {
    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
}

$destPath = Join-Path $installDir "fedlite.exe"
$tmpPath  = Join-Path $installDir "fedlite.exe.tmp"

Write-Host "[*] Downloading fedlite $releaseTag for Windows (amd64)..." -ForegroundColor Cyan

Invoke-WebRequest -Uri $url -OutFile $tmpPath -UseBasicParsing
Move-Item -Path $tmpPath -Destination $destPath -Force

# 2. Add to User Environment PATH permanently if not present
$userPath = [Environment]::GetEnvironmentVariable("Path", [EnvironmentVariableTarget]::User)
$pathParts = $userPath -split ';' | Where-Object { $_ -ne "" }

if ($pathParts -notcontains $installDir) {
    Write-Host "[*] Adding $installDir to User PATH..." -ForegroundColor Yellow
    $newPath = ($pathParts + $installDir) -join ';'
    [Environment]::SetEnvironmentVariable("Path", $newPath, [EnvironmentVariableTarget]::User)
}

# 3. Inject directly into current session so 'fedlite' works IMMEDIATELY
$sessionParts = $env:Path -split ';' | Where-Object { $_ -ne "" }
if ($sessionParts -notcontains $installDir) {
    $env:Path = "$installDir;$env:Path"
}

Write-Host "[+] Successfully installed fedlite $releaseTag to: $destPath" -ForegroundColor Green
Write-Host "[+] You can now run fedlite immediately by typing: fedlite" -ForegroundColor Green
