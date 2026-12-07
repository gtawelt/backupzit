<#
  Packs the Windows recovery kit of a release: the agent, the graphical
  recovery program, the scripts that build the Windows recovery ISO on the
  user's PC (Windows PE may not be redistributed) and the license texts.

    .\packaging\winpe\build-kit.ps1 -Version 0.72.0

  Run after packaging\windows\build-msi.ps1, which leaves the programs in
  bin\msi. Output: dist\backupzit-recovery-kit-windows-<version>.zip with
  one folder, backupzit-recovery-kit. The release publishes it as
  backupzit-recovery-kit-windows.zip (packaging/publish-release.sh), and
  the console's Recovery media page offers it.
#>
param(
    [Parameter(Mandatory = $true)][string]$Version,
    [string]$BinDir = ""
)
$ErrorActionPreference = "Stop"
$root = Resolve-Path (Join-Path $PSScriptRoot "..\..")
if (-not $BinDir) { $BinDir = Join-Path $root "bin\msi" }
$dist = Join-Path $root "dist"
$stage = Join-Path $root "bin\kit"
$kit = Join-Path $stage "backupzit-recovery-kit"
if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
New-Item -ItemType Directory -Force $kit, (Join-Path $kit "drivers"), $dist | Out-Null

$files = [ordered]@{
    "backupzit-agent.exe"                   = Join-Path $BinDir "backupzit-agent.exe"
    "backupzit-recovery.exe"                = Join-Path $BinDir "backupzit-recovery.exe"
    "backupzit-recovery.exe.manifest"       = Join-Path $root "cmd\backupzit-recovery\backupzit-recovery.exe.manifest"
    "build-winpe.ps1"                       = Join-Path $PSScriptRoot "build-winpe.ps1"
    "make-recovery-iso.ps1"                 = Join-Path $PSScriptRoot "make-recovery-iso.ps1"
    "LICENSE.txt"                           = Join-Path $root "LICENSE"
    "THIRD_PARTY_LICENSES.txt"              = Join-Path $root "THIRD_PARTY_LICENSES.txt"
}
foreach ($name in $files.Keys) {
    $src = $files[$name]
    if (-not (Test-Path $src)) { throw "missing $src (build the MSI first: packaging\windows\build-msi.ps1)" }
    Copy-Item $src (Join-Path $kit $name)
}
# Text files with Windows line ends (the checkout may have LF): cmd.exe
# misreads labels and blocks of a batch file with LF only, and Notepad of
# older Windows shows one long line.
function Copy-Crlf([string]$src, [string]$dst) {
    $text = [IO.File]::ReadAllText($src) -replace "`r`n", "`n" -replace "`n", "`r`n"
    [IO.File]::WriteAllText($dst, $text, (New-Object Text.UTF8Encoding($false)))
}
Copy-Crlf (Join-Path $PSScriptRoot "build-recovery-iso.cmd") (Join-Path $kit "Build recovery ISO.cmd")
Copy-Crlf (Join-Path $PSScriptRoot "kit-README.txt") (Join-Path $kit "README.txt")
Set-Content -Path (Join-Path $kit "drivers\README.txt") -Encoding ASCII -Value (
    "Put driver folders (with .inf files) here, e.g. the VirtIO drivers for Proxmox/KVM VMs.`r`n" +
    "They are added to Windows PE and used by a restore onto new hardware.")
Set-Content -Path (Join-Path $kit "VERSION.txt") -Encoding ASCII -Value $Version

$zip = Join-Path $dist "backupzit-recovery-kit-windows-$Version.zip"
if (Test-Path $zip) { Remove-Item -Force $zip }
Compress-Archive -Path $kit -DestinationPath $zip -CompressionLevel Optimal
Write-Output "built $zip ($([math]::Round((Get-Item $zip).Length / 1MB)) MB)"
