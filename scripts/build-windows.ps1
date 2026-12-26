# OpenNoFrp Desktop - Native Windows Build & Packaging Script
# Pure ASCII for reliable execution under Windows PowerShell 5.1 and PowerShell 7+.
#
# Usage examples:
#   .\scripts\build-windows.ps1
#   .\scripts\build-windows.ps1 -Version 0.2.0 -Arch all
#   .\scripts\build-windows.ps1 -Version 0.2.0 -Arch amd64 -SkipInstaller
#
# Outputs (under .\dist\ by default):
#   - opennofrp-desktop-windows-<arch>.exe
#   - OpenNoFrp-windowsDesktop-<version>-windows-<arch>-portable.zip (with WINTUN-LICENSE.txt)
#   - OpenNoFrp-windowsDesktop-<version>-windows-<arch>-setup.exe (if makensis is installed)
#   - SHA256SUMS.txt

[CmdletBinding()]
param(
    [string]$Version = '',
    [string]$Commit = '',
    [string]$BuildDate = '',
    [ValidateSet('amd64', 'arm64', 'all')]
    [string]$Arch = 'amd64',
    [string]$OutDir = 'dist',
    [switch]$SkipFrontend,
    [switch]$SkipInstaller,
    [switch]$RequireInstaller,
    [switch]$SkipWinRes,
    [switch]$SkipZip
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Write-Step {
    param([string]$Message)
    Write-Host "[build-windows] $Message" -ForegroundColor Cyan
}

function Write-WarnLine {
    param([string]$Message)
    Write-Warning "[build-windows] $Message"
}

function Resolve-CleanVersion {
    param([string]$RawVersion, [string]$RepoRoot)

    $v = $RawVersion.Trim()
    if ([string]::IsNullOrWhiteSpace($v)) {
        $wailsJson = Join-Path $RepoRoot 'wails.json'
        if (Test-Path -LiteralPath $wailsJson) {
            try {
                $cfg = Get-Content -LiteralPath $wailsJson -Raw | ConvertFrom-Json
                if ($null -ne $cfg.info -and -not [string]::IsNullOrWhiteSpace($cfg.info.productVersion)) {
                    $v = $cfg.info.productVersion.Trim()
                }
            } catch {
                $v = ''
            }
        }
    }
    if ([string]::IsNullOrWhiteSpace($v)) {
        $v = '0.1.2'
    }
    return $v.TrimStart('v', 'V')
}

function ConvertTo-FourPartVersion {
    param([string]$SemVer)
    $numeric = ($SemVer -split '[-+]')[0]
    $parts = @($numeric -split '\.')
    $nums = New-Object System.Collections.Generic.List[int]
    foreach ($p in $parts) {
        $parsed = 0
        if ([int]::TryParse($p, [ref]$parsed) -and $parsed -ge 0) {
            $nums.Add($parsed)
        }
    }
    while ($nums.Count -lt 4) {
        $nums.Add(0)
    }
    return '{0}.{1}.{2}.{3}' -f $nums[0], $nums[1], $nums[2], $nums[3]
}

function Write-Utf8LfFile {
    param(
        [string]$Path,
        [string]$Content
    )
    $lfContent = $Content -replace "`r`n", "`n"
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($Path, $lfContent, $utf8NoBom)
}

function Find-MakensisPath {
    $cmd = Get-Command 'makensis.exe' -ErrorAction SilentlyContinue
    if ($null -ne $cmd) {
        return $cmd.Source
    }
    $cmd2 = Get-Command 'makensis' -ErrorAction SilentlyContinue
    if ($null -ne $cmd2) {
        return $cmd2.Source
    }
    $candidates = @(
        (Join-Path $env:ProgramFiles 'NSIS\makensis.exe'),
        (Join-Path ${env:ProgramFiles(x86)} 'NSIS\makensis.exe'),
        'C:\Program Files (x86)\NSIS\makensis.exe',
        'C:\Program Files\NSIS\makensis.exe'
    )
    foreach ($c in $candidates) {
        if (-not [string]::IsNullOrWhiteSpace($c) -and (Test-Path -LiteralPath $c -PathType Leaf)) {
            return $c
        }
    }
    return $null
}

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$CleanVersion = Resolve-CleanVersion -RawVersion $Version -RepoRoot $RepoRoot
$VersionTag = "v$CleanVersion"
$Version4 = ConvertTo-FourPartVersion -SemVer $CleanVersion

if ([string]::IsNullOrWhiteSpace($Commit)) {
    try {
        $gitOut = & git -C $RepoRoot rev-parse --short HEAD 2>$null
        if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($gitOut)) {
            $Commit = ($gitOut | Select-Object -First 1).Trim()
        } else {
            $Commit = 'dev'
        }
    } catch {
        $Commit = 'dev'
    }
}

if ([string]::IsNullOrWhiteSpace($BuildDate)) {
    $BuildDate = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
}

$OutPath = if ([System.IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $RepoRoot $OutDir }
New-Item -ItemType Directory -Path $OutPath -Force | Out-Null

$WintunLicense = Join-Path $RepoRoot 'internal\core\wintunutil\assets\WINTUN-LICENSE.txt'
$NsisScript = Join-Path $RepoRoot 'build\windows\installer\project.nsi'
$AppIcon = Join-Path $RepoRoot 'build\windows\icon.ico'

if (-not (Test-Path -LiteralPath $WintunLicense -PathType Leaf)) {
    throw "Missing required Wintun license file: $WintunLicense"
}

Write-Step "Building OpenNoFrp Desktop $VersionTag (commit=$Commit, date=$BuildDate, arch=$Arch)"

# 1. Build frontend assets
if (-not $SkipFrontend) {
    $FrontendDir = Join-Path $RepoRoot 'frontend'
    $PkgJson = Join-Path $FrontendDir 'package.json'
    if (Test-Path -LiteralPath $PkgJson -PathType Leaf) {
        Write-Step "Building frontend in $FrontendDir"
        Push-Location $FrontendDir
        try {
            $NodeModules = Join-Path $FrontendDir 'node_modules'
            if (-not (Test-Path -LiteralPath $NodeModules -PathType Container)) {
                $LockFile = Join-Path $FrontendDir 'package-lock.json'
                if (Test-Path -LiteralPath $LockFile -PathType Leaf) {
                    & npm ci
                } else {
                    & npm install
                }
                if ($LASTEXITCODE -ne 0) {
                    throw "npm dependency install failed with exit code $LASTEXITCODE"
                }
            }
            & npm run build
            if ($LASTEXITCODE -ne 0) {
                throw "npm run build failed with exit code $LASTEXITCODE"
            }
        } finally {
            Pop-Location
        }
    } else {
        Write-WarnLine "frontend/package.json not found; using existing frontend/dist assets."
    }
}

$TargetArchs = if ($Arch -eq 'all') { @('amd64', 'arm64') } else { @($Arch) }
$Makensis = if (-not $SkipInstaller) { Find-MakensisPath } else { $null }
if ($RequireInstaller -and $SkipInstaller) {
    throw "-RequireInstaller cannot be combined with -SkipInstaller."
}
if (-not $SkipInstaller -and [string]::IsNullOrWhiteSpace($Makensis)) {
    if ($RequireInstaller) {
        throw "makensis.exe not found on PATH or standard NSIS directories (-RequireInstaller was specified)."
    }
    Write-WarnLine "makensis.exe not found on PATH or standard NSIS directories; skipping NSIS installer build."
}
if ($RequireInstaller -and -not (Test-Path -LiteralPath $NsisScript -PathType Leaf)) {
    throw "NSIS script not found: $NsisScript"
}

$ProducedFiles = New-Object System.Collections.Generic.List[string]

$LdFlags = @(
    '-H=windowsgui',
    '-s',
    '-w',
    "-X opennofrp-windowsdesktop/internal/core/version.Version=$VersionTag",
    "-X opennofrp-windowsdesktop/internal/core/version.Commit=$Commit",
    "-X opennofrp-windowsdesktop/internal/core/version.BuildDate=$BuildDate"
) -join ' '

$WinResDir = Join-Path $RepoRoot 'cmd\opennofrp-desktop'
$WinResConfig = 'build/windows/winres/winres.json'
$WinResOutPrefix = 'cmd/opennofrp-desktop/rsrc'

Push-Location $RepoRoot
try {
    if (-not $SkipWinRes) {
        $WinResCmd = Get-Command 'go-winres' -ErrorAction SilentlyContinue
        Write-Step "Generating Windows PE resources (.syso) via go-winres"
        if ($null -ne $WinResCmd) {
            & $WinResCmd.Source make `
                --in $WinResConfig `
                --out $WinResOutPrefix `
                --arch 'amd64,arm64' `
                --product-version $CleanVersion `
                --file-version $Version4
        } else {
            & go run github.com/tc-hib/go-winres@v0.3.3 make `
                --in $WinResConfig `
                --out $WinResOutPrefix `
                --arch 'amd64,arm64' `
                --product-version $CleanVersion `
                --file-version $Version4
        }
        if ($LASTEXITCODE -ne 0) {
            throw "go-winres failed with exit code $LASTEXITCODE"
        }
    }

    foreach ($TargetArch in $TargetArchs) {
        $BinName = "opennofrp-desktop-windows-$TargetArch.exe"
        $BinPath = Join-Path $OutPath $BinName

        Write-Step "Compiling $BinName (GOOS=windows GOARCH=$TargetArch CGO_ENABLED=0)"
        $prevGOOS = $env:GOOS
        $prevGOARCH = $env:GOARCH
        $prevCGO = $env:CGO_ENABLED
        try {
            $env:GOOS = 'windows'
            $env:GOARCH = $TargetArch
            $env:CGO_ENABLED = '0'
            & go build -trimpath -tags "desktop,production" -ldflags $LdFlags -o $BinPath ./cmd/opennofrp-desktop
            if ($LASTEXITCODE -ne 0) {
                throw "go build failed for windows/$TargetArch with exit code $LASTEXITCODE"
            }
        } finally {
            $env:GOOS = $prevGOOS
            $env:GOARCH = $prevGOARCH
            $env:CGO_ENABLED = $prevCGO
        }
        $ProducedFiles.Add($BinPath)

        # Package portable .zip bundle with WINTUN-LICENSE.txt
        if (-not $SkipZip) {
            $ZipName = "OpenNoFrp-windowsDesktop-$CleanVersion-windows-$TargetArch-portable.zip"
            $ZipPath = Join-Path $OutPath $ZipName
            $StageDir = Join-Path $OutPath ("stage-portable-$TargetArch")
            if (Test-Path -LiteralPath $StageDir) {
                Remove-Item -LiteralPath $StageDir -Recurse -Force
            }
            New-Item -ItemType Directory -Path $StageDir -Force | Out-Null
            try {
                Copy-Item -LiteralPath $BinPath -Destination (Join-Path $StageDir 'opennofrp-desktop.exe') -Force
                Copy-Item -LiteralPath $WintunLicense -Destination (Join-Path $StageDir 'WINTUN-LICENSE.txt') -Force
                $PortableNotes = @"
OpenNoFrp Desktop $VersionTag (windows/$TargetArch Portable)
============================================================

True Portable Mode (Zero C: Writes):
- This archive includes an empty `portable.flag` file beside opennofrp-desktop.exe.
- When `portable.flag` is present, all configs, profiles, credentials, state, and
  logs are stored in a local `data\` folder next to opennofrp-desktop.exe, with
  zero writes to the C: drive (%AppData% / %ProgramData%).

Quick Start:
1. Extract this archive to any folder (e.g. D:\Apps\OpenNoFrp) and run
   opennofrp-desktop.exe directly (standard user privileges).
2. For transparent source-IP preservation (Wintun + gVisor) and background
   daemon operation, install the Windows SCM service from the in-app Services
   view, or run in an Administrator PowerShell:

     .\opennofrp-desktop.exe service install -name OpenNoFrpClient
     .\opennofrp-desktop.exe service start -name OpenNoFrpClient

3. Custom data directory (non-C drive supported):

     .\opennofrp-desktop.exe service install -name OpenNoFrpClient -c "D:\OpenNoFrp\client.toml" -state-dir "D:\OpenNoFrp"

Third-Party Notice:
This package embeds WireGuard LLC's Wintun driver binaries. See WINTUN-LICENSE.txt.
"@
                Write-Utf8LfFile -Path (Join-Path $StageDir 'PORTABLE-README.txt') -Content $PortableNotes
                Write-Utf8LfFile -Path (Join-Path $StageDir 'portable.flag') -Content ''

                if (Test-Path -LiteralPath $ZipPath) {
                    Remove-Item -LiteralPath $ZipPath -Force
                }
                Write-Step "Creating portable bundle $ZipName"
                Compress-Archive -Path (Join-Path $StageDir '*') -DestinationPath $ZipPath -CompressionLevel Optimal
                $ProducedFiles.Add($ZipPath)
            } finally {
                if (Test-Path -LiteralPath $StageDir) {
                    Remove-Item -LiteralPath $StageDir -Recurse -Force
                }
            }
        }

        # Build NSIS installer if makensis is available
        if (-not $SkipInstaller -and -not [string]::IsNullOrWhiteSpace($Makensis)) {
            if (-not (Test-Path -LiteralPath $NsisScript -PathType Leaf)) {
                Write-WarnLine "NSIS script not found: $NsisScript"
            } else {
                $SetupName = "OpenNoFrp-windowsDesktop-$CleanVersion-windows-$TargetArch-setup.exe"
                $SetupPath = Join-Path $OutPath $SetupName
                Write-Step "Building NSIS installer $SetupName"
                $MakensisOut = & $Makensis `
                    "/INPUTCHARSET" `
                    "UTF8" `
                    "/DPRODUCT_VERSION=$CleanVersion" `
                    "/DPRODUCT_VERSION_4=$Version4" `
                    "/DBUILD_ARCH=$TargetArch" `
                    "/DAPP_BINARY=$BinPath" `
                    "/DWINTUN_LICENSE=$WintunLicense" `
                    "/DAPP_ICON=$AppIcon" `
                    "/DOUT_FILE=$SetupPath" `
                    $NsisScript 2>&1 | ForEach-Object { Write-Host $_; $_ }
                if ($LASTEXITCODE -ne 0) {
                    throw "makensis failed for windows/$TargetArch with exit code $LASTEXITCODE"
                }
                if (($MakensisOut | Out-String) -match 'unknown variable/constant') {
                    throw "makensis emitted unknown variable/constant warning for windows/$TargetArch"
                }
                $ProducedFiles.Add($SetupPath)
            }
        }
    }

    # Generate SHA256SUMS.txt
    $ChecksumsPath = Join-Path $OutPath 'SHA256SUMS.txt'
    $Lines = New-Object System.Collections.Generic.List[string]
    foreach ($FilePath in ($ProducedFiles | Sort-Object)) {
        if (Test-Path -LiteralPath $FilePath -PathType Leaf) {
            $Hash = (Get-FileHash -LiteralPath $FilePath -Algorithm SHA256).Hash.ToLowerInvariant()
            $Leaf = Split-Path -Path $FilePath -Leaf
            $Lines.Add("$Hash  $Leaf")
        }
    }
    $ChecksumsContent = if ($Lines.Count -gt 0) { ($Lines -join "`n") + "`n" } else { '' }
    Write-Utf8LfFile -Path $ChecksumsPath -Content $ChecksumsContent
    Write-Step "Wrote checksums to $ChecksumsPath"
} finally {
    Get-ChildItem -LiteralPath $WinResDir -Filter 'rsrc_*.syso' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
    Pop-Location
}

Write-Step "Build complete. Artifacts in ${OutPath}:"
Get-ChildItem -LiteralPath $OutPath | Format-Table Name, Length -AutoSize
