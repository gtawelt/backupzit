<#
  Builds the BackupZit Windows recovery ISO from the Windows recovery kit
  (backupzit-recovery-kit-windows.zip, published with every release and
  offered on the console's Recovery media page). "Build recovery ISO.cmd"
  in the kit runs this script elevated; it can also be run directly from
  an administrator PowerShell:

    .\make-recovery-iso.ps1 [-Out D:\backupzit-recovery.iso] [-InstallAdk] [build-winpe.ps1 parameters]

  Windows PE may not be redistributed, so the release carries no Windows
  recovery ISO. This script builds it here, from Microsoft's free Windows
  ADK and its Windows PE add-on. Without them it offers to download and
  install both from Microsoft (Deployment Tools and Windows PE only, about
  4 GB); they are installed under Microsoft's license terms, which whoever
  installs them accepts. -InstallAdk installs them without asking.

  What lies in the kit folder goes onto the medium:
    recovery.json   (Recovery media page, "Download recovery.json"): the
                    recovery environment connects to the console without
                    typing
    *.bzaccess      (an access package from the same page): restores
                    without the console, with only its passphrase
    drivers\        (folders with .inf drivers, e.g. VirtIO for Proxmox):
                    added to Windows PE and to a restore onto new hardware

  Further parameters are passed to build-winpe.ps1, e.g. -Language de-de,
  -IncludeHostDrivers, -UsbDrive F: -Force or -PowerShell.
#>
param(
    [string]$Out = "",
    [switch]$InstallAdk
)
$ErrorActionPreference = "Stop"
$kit = $PSScriptRoot

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Run this as administrator (double-click 'Build recovery ISO.cmd', or an administrator PowerShell)."
}
if ([Environment]::Is64BitOperatingSystem -eq $false) { throw "Windows PE for BackupZit is built on 64-bit Windows." }

# The ADK the kit installs when none is there: the release of Windows 11
# 24H2/25H2 and Server 2025, which builds Windows PE for every Windows the
# agent supports (https://learn.microsoft.com/windows-hardware/get-started/adk-install).
$adkUrl = "https://go.microsoft.com/fwlink/?linkid=2289980"
$peUrl = "https://go.microsoft.com/fwlink/?linkid=2289981"
$licenseUrl = "https://learn.microsoft.com/windows-hardware/get-started/adk-install"

$adk = Join-Path ${env:ProgramFiles(x86)} "Windows Kits\10\Assessment and Deployment Kit"
function Test-DeploymentTools { Test-Path (Join-Path $adk "Deployment Tools\DandISetEnv.bat") }
function Test-WindowsPE { Test-Path (Join-Path $adk "Windows Preinstallation Environment\amd64\en-us\winpe.wim") }

function Install-AdkPart([string]$what, [string]$url, [string]$file, [string]$feature) {
    $dir = Join-Path $env:TEMP "backupzit-adk"
    New-Item -ItemType Directory -Force $dir | Out-Null
    $setup = Join-Path $dir $file
    Write-Output "downloading $what from Microsoft"
    # Windows PowerShell 5.1 may not offer TLS 1.2 by default, and its
    # progress bar slows the download down many times.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    $pp = $ProgressPreference
    $ProgressPreference = "SilentlyContinue"
    try { Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $setup }
    finally { $ProgressPreference = $pp }
    $sig = Get-AuthenticodeSignature $setup
    if ($sig.Status -ne "Valid" -or $sig.SignerCertificate.Subject -notmatch "O=Microsoft Corporation") {
        throw "$file is not signed by Microsoft ($($sig.Status)); not running it"
    }
    Write-Output "installing $what (this downloads its parts and takes a while)"
    $p = Start-Process -FilePath $setup -ArgumentList @("/quiet", "/norestart", "/ceip", "off", "/features", $feature) -Wait -PassThru
    # 3010: installed, a restart is recommended (not needed for copype).
    if ($p.ExitCode -ne 0 -and $p.ExitCode -ne 3010) {
        throw "$what setup failed (exit code $($p.ExitCode)); see %TEMP%\adk and %TEMP%\adkwinpeaddons"
    }
}

if (-not (Test-DeploymentTools) -or -not (Test-WindowsPE)) {
    $missing = @()
    if (-not (Test-DeploymentTools)) { $missing += "Windows ADK (Deployment Tools)" }
    if (-not (Test-WindowsPE)) { $missing += "Windows PE add-on" }
    Write-Output ""
    Write-Output "Not installed: $($missing -join ', ')."
    Write-Output "Windows PE comes from Microsoft's free Windows ADK and may not be shipped with BackupZit,"
    Write-Output "so it is installed on this PC (about 4 GB, under Microsoft's license terms: $licenseUrl)."
    if (-not $InstallAdk) {
        $answer = Read-Host "Download and install it from Microsoft now? [Y/n]"
        if ($answer -and $answer -notmatch '^(y|yes|j|ja)$') {
            throw "Install the Windows ADK (Deployment Tools) and the Windows PE add-on from $licenseUrl, then run this again."
        }
    }
    if (-not (Test-DeploymentTools)) { Install-AdkPart "the Windows ADK" $adkUrl "adksetup.exe" "OptionId.DeploymentTools" }
    if (-not (Test-WindowsPE)) { Install-AdkPart "the Windows PE add-on" $peUrl "adkwinpesetup.exe" "OptionId.WindowsPreinstallationEnvironment" }
    if (-not (Test-DeploymentTools) -or -not (Test-WindowsPE)) { throw "the Windows ADK or its Windows PE add-on is still missing after the setup" }
}

if (-not $Out) { $Out = Join-Path $kit "backupzit-recovery.iso" }
$build = @{ AgentExe = (Join-Path $kit "backupzit-agent.exe"); Out = $Out }
$json = Join-Path $kit "recovery.json"
if (Test-Path $json) {
    Write-Output "recovery.json found: the medium connects to the console without typing"
    $build.RecoveryJson = $json
}
else {
    Write-Output "no recovery.json in the kit folder: the medium asks for the server address and a recovery code"
}
$pkg = @(Get-ChildItem -Path $kit -Filter "*.bzaccess" -File | Sort-Object LastWriteTime -Descending)
if ($pkg.Count -gt 0) {
    if ($pkg.Count -gt 1) { Write-Warning "several access packages in the kit folder; using the newest, $($pkg[0].Name)" }
    $build.AccessPackage = $pkg[0].FullName
}
$drivers = Join-Path $kit "drivers"
if ((Test-Path $drivers) -and @(Get-ChildItem -Path $drivers -Recurse -Filter "*.inf" -File).Count -gt 0) {
    Write-Output "adding the drivers in $drivers"
    $build.DriverDir = @($drivers)
}

& (Join-Path $kit "build-winpe.ps1") @build @args
Write-Output ""
Write-Output "Done: $Out"
Write-Output "Write it to a USB stick with Rufus or balenaEtcher, or attach it to a virtual machine."
