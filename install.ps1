# install.ps1 — download and install the latest bleat release binary on Windows.
#
# Usage (PowerShell):
#   irm https://raw.githubusercontent.com/goatherdai/bleat/main/install.ps1 | iex
#
# Installs to %LOCALAPPDATA%\bleat when available, else %USERPROFILE%\.local\bin.
# Set $env:BLEAT_INSTALL_DIR to override.
#
# The release asset names used here (bleat-windows-<arch>.exe) come from the
# matrix in .github/workflows/release-please.yml — that workflow is the source
# of truth for asset naming.
$ErrorActionPreference = 'Stop'

$Repo     = 'goatherdai/bleat'
$BinName  = 'bleat'

function Write-Info($msg) { Write-Host "==> $msg" -ForegroundColor Blue }
function Write-Warn2($msg) { Write-Warning $msg }

# --- architecture detection --------------------------------------------
switch ($env:PROCESSOR_ARCHITECTURE) {
    'AMD64' { $Arch = 'amd64' }
    'ARM64' { $Arch = 'arm64' }
    default {
        Write-Host "error: unsupported architecture: $env:PROCESSOR_ARCHITECTURE (bleat ships amd64 and arm64 binaries)" -ForegroundColor Red
        exit 1
    }
}

$Asset = "$BinName-windows-$Arch.exe"

# --- install directory --------------------------------------------------
if ($env:BLEAT_INSTALL_DIR) {
    $InstallDir = $env:BLEAT_INSTALL_DIR
} elseif ($env:LOCALAPPDATA) {
    $InstallDir = Join-Path $env:LOCALAPPDATA $BinName
} else {
    $InstallDir = Join-Path $env:USERPROFILE '.local\bin'
}
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
Write-Info "Installing to $InstallDir"

# --- download (staged) --------------------------------------------------
# Download to a staging path first so a failed/short download can never
# truncate a working bleat.exe that is already installed.
$Url    = "https://github.com/$Repo/releases/latest/download/$Asset"
$Target = Join-Path $InstallDir "$BinName.exe"
$Staged = "$Target.new"
Write-Info "Downloading $Asset"
try {
    Invoke-WebRequest -Uri $Url -OutFile $Staged -UseBasicParsing
} catch {
    Write-Host "error: failed to download $Url" -ForegroundColor Red
    Write-Host "There may be no release published yet, or the asset is missing from the latest release."
    Write-Host "You can build from source instead:  go install github.com/$Repo/cmd/$BinName@latest"
    Remove-Item -ErrorAction SilentlyContinue $Staged
    exit 1
}

# --- promote the staged binary -----------------------------------------
$HadOld = Test-Path $Target
if ($HadOld) {
    Move-Item -Force $Target "$Target.old" -ErrorAction SilentlyContinue
}
try {
    Move-Item -Force $Staged $Target -ErrorAction Stop
} catch {
    # Restore the previous binary so a failed promote is not a broken install.
    if ($HadOld -and -not (Test-Path $Target) -and (Test-Path "$Target.old")) {
        Move-Item -Force "$Target.old" $Target -ErrorAction SilentlyContinue
    }
    throw "could not promote $Staged to $Target : $_"
}
if ($HadOld) {
    Remove-Item -Force -ErrorAction SilentlyContinue "$Target.old"
}
Write-Info "Installed bleat windows/$Arch to $Target"

# --- PATH hint ----------------------------------------------------------
$UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not $UserPath -or ($UserPath -split ';') -notcontains $InstallDir) {
    Write-Warn2 "$InstallDir is not on your PATH. Add it with:"
    Write-Warn2 "  [Environment]::SetEnvironmentVariable('Path', `"$InstallDir;`$env:Path`", 'User')"
}

# --- report installed version ------------------------------------------
try { & $Target version } catch { }
Write-Info "Done. Run '$BinName prime' to get started."
