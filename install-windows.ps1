# FEDERaiDE Windows Installer
$ErrorActionPreference = "Stop"

$interactive = $Host.Name -eq "ConsoleHost" -and -not [Console]::IsOutputRedirected -and $env:TERM -ne "dumb"
$useColor = $interactive -and -not $env:NO_COLOR

function Write-InstallStatus($label, $message, $color = "Cyan") {
    $heading = "  {0,-9} " -f $label
    if ($useColor) {
        Write-Host $heading -ForegroundColor $color -NoNewline
        Write-Host $message
    } else {
        Write-Host "$heading$message"
    }
}

function Format-BinarySize([long]$bytes) {
    if ($bytes -ge 1GB) { return "{0:F1} GiB" -f ($bytes / 1GB) }
    if ($bytes -ge 1MB) { return "{0:F1} MiB" -f ($bytes / 1MB) }
    if ($bytes -ge 1KB) { return "{0:F1} KiB" -f ($bytes / 1KB) }
    return "$bytes B"
}

function Save-ReleaseBinary($uri, $destination, $downloadLabel) {
    $fetch = {
        param($uri, $destination)
        $ErrorActionPreference = "Stop"
        $ProgressPreference = "SilentlyContinue"
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        Invoke-WebRequest -Uri $uri -OutFile $destination -UseBasicParsing
    }
    if (-not $interactive) {
        & $fetch $uri $destination
        return
    }

    $frames = @('|', '/', '-', '\')
    $index = 0
    $line = "  | Downloading $downloadLabel"
    $job = Start-Job -ScriptBlock $fetch -ArgumentList $uri, $destination
    try {
        while ($job.State -in @("NotStarted", "Running")) {
            $frame = $frames[$index % $frames.Count]
            $line = "  $frame Downloading $downloadLabel"
            if ($useColor) {
                Write-Host "`r$line" -ForegroundColor Cyan -NoNewline
            } else {
                Write-Host "`r$line" -NoNewline
            }
            $index++
            Start-Sleep -Milliseconds 120
        }
        Receive-Job -Job $job -ErrorAction Stop
        if ($job.State -ne "Completed") {
            throw "Could not download federaide."
        }
    } finally {
        Write-Host ("`r" + (" " * $line.Length) + "`r") -NoNewline
        Remove-Job -Job $job -Force
    }
}

Write-Host ""
if ($useColor) {
    Write-Host "  FEDERaiDE" -ForegroundColor Cyan
    Write-Host "  Rock Lab Private Limited" -ForegroundColor Magenta
} else {
    Write-Host "  FEDERaiDE"
    Write-Host "  Rock Lab Private Limited"
}
Write-Host ""

$repo = "ROCK-LAB-PRIVATE-LIMITED/federaide"
$releaseApi = "https://api.github.com/repos/$repo/releases/latest"
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
Write-InstallStatus "Release" "Checking GitHub for the latest version"
$release = Invoke-RestMethod -Uri $releaseApi -UseBasicParsing
$releaseTag = $release.tag_name
if ($releaseTag -notmatch '\A[a-zA-Z0-9._+-]+\z') {
    throw "Invalid federaide release tag."
}
$asset = "federaide-$releaseTag.exe"
$selectedAsset = $release.assets | Where-Object { $_.name -eq $asset } | Select-Object -First 1
if (-not $selectedAsset) {
    throw "No federaide $releaseTag download for Windows (amd64)."
}
$url = "https://github.com/$repo/releases/download/$releaseTag/$asset"

# 1. Target directory inside user LocalAppData
$installDir = Join-Path $env:LOCALAPPDATA "federaide"
if (-not (Test-Path $installDir)) {
    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
}

$destPath = Join-Path $installDir "federaide.exe"
$tmpPath = Join-Path $installDir ("federaide.exe.tmp." + [Guid]::NewGuid().ToString("N"))

$sizeSuffix = if ($null -ne $selectedAsset.size) {
    "  |  $(Format-BinarySize $selectedAsset.size)"
}
Write-InstallStatus "Download" "$releaseTag  |  $asset$sizeSuffix"
try {
    Save-ReleaseBinary $url $tmpPath "$releaseTag$sizeSuffix"
    if (-not $sizeSuffix) {
        Write-InstallStatus "Size" (Format-BinarySize (Get-Item -LiteralPath $tmpPath).Length)
    }
    Move-Item -LiteralPath $tmpPath -Destination $destPath -Force
} finally {
    if (Test-Path -LiteralPath $tmpPath) {
        Remove-Item -LiteralPath $tmpPath -Force
    }
}

$idePath = Join-Path $installDir "ide.cmd"
if (-not (Get-Command ide -ErrorAction SilentlyContinue) -and -not (Test-Path -LiteralPath $idePath)) {
    try {
        $shortcut = [System.IO.File]::Open($idePath, [System.IO.FileMode]::CreateNew)
        try {
            $bytes = [Text.Encoding]::ASCII.GetBytes('@"%~dp0federaide.exe" ide %*' + "`r`n")
            $shortcut.Write($bytes, 0, $bytes.Length)
        } finally {
            $shortcut.Dispose()
        }
    } catch {
        Write-Warning "IDE shortcut unavailable. Use federaide ide instead."
    }
}

# 2. Add to User Environment PATH permanently if not present
$userPath = [Environment]::GetEnvironmentVariable("Path", [EnvironmentVariableTarget]::User)
$pathParts = $userPath -split ';' | Where-Object { $_ -ne "" }

if ($pathParts -notcontains $installDir) {
    Write-InstallStatus "PATH" "Adding $installDir to your user PATH" "Yellow"
    $newPath = ($pathParts + $installDir) -join ';'
    [Environment]::SetEnvironmentVariable("Path", $newPath, [EnvironmentVariableTarget]::User)
}

# 3. Inject directly into current session so 'federaide' works IMMEDIATELY
$sessionParts = $env:Path -split ';' | Where-Object { $_ -ne "" }
if ($sessionParts -notcontains $installDir) {
    $env:Path = "$installDir;$env:Path"
}

Write-Host ""
Write-InstallStatus "Installed" "federaide $releaseTag" "Green"
Write-InstallStatus "Location" $destPath
Write-InstallStatus "Launch" "federaide"
Write-Host ""
