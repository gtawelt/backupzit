#requires -Version 5.1
<#
  Orchestriert Bau und Rueckgabe auf winsrv2025 (Host + Linux-Build-VM bzt-build).

    .\packaging\build-all.ps1 [-Version 0.76.0-gtawelt.1]

  PS 5.1-kompatibel (kein &&, kein ||, kein Ternary, kein ??).
  Kein Signieren (kein -SignThumbprint, kein KEY), keine Tests im Bau-Lauf.
#>
param(
    [string]$Version,
    [string]$RepoPath = 'F:\src\backupzit',
    [string]$VmUser = 'bzt',
    [string]$VmHost = $env:BZT_BUILD_VM_HOST,
    [string]$OutRoot = 'F:\bzt\build-out'
)
$ErrorActionPreference = 'Stop'

if (-not $VmHost) { $VmHost = '192.168.0.175' }
$vmTarget = "$VmUser@$VmHost"

# Version aus exaktem Git-Tag oder Parameter (D-09)
if (-not $Version) {
    $tag = & git -C $RepoPath describe --tags --exact-match HEAD 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $tag) { throw "exact tag required: pass -Version" }
    $Version = ($tag | Select-Object -First 1).Trim()
    if ($Version.StartsWith('v')) { $Version = $Version.Substring(1) }
}
if ($Version -notmatch '^(\d+)\.(\d+)\.(\d+)(-gtawelt\.(\d+))?$') { throw "Version must start with major.minor.patch, got '$Version'" }

# Host-Schritt: go build ./... und MSI (D-03, D-12)
Push-Location $RepoPath
try {
    & go build ./...
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
} finally { Pop-Location }
& powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $RepoPath 'packaging\windows\build-msi.ps1') -Version $Version
if ($LASTEXITCODE -ne 0) { throw "build-msi.ps1 failed" }
$msiName = "backupzit-agent-$Version-x64.msi"
$msiPath = Join-Path $RepoPath "dist\$msiName"

# Commit und Kurz-Hash
$commit = ((& git -C $RepoPath rev-parse HEAD) | Select-Object -First 1).Trim()
if ($LASTEXITCODE -ne 0) { throw "git rev-parse HEAD auf dem Host fehlgeschlagen" }
$short = $commit.Substring(0, 8)

# Quelluebergabe Host -> VM (D-13): git archive als Datei, scp, tar -xf
$tarName = "backupzit-src-$short.tar"
$tarPath = Join-Path $env:TEMP $tarName
& git -C $RepoPath archive --format=tar -o $tarPath $commit
if ($LASTEXITCODE -ne 0) { throw "git archive failed" }
& scp -o BatchMode=yes $tarPath "${vmTarget}:/tmp/$tarName"
if ($LASTEXITCODE -ne 0) { throw "scp Quellarchiv fehlgeschlagen" }
& ssh -o BatchMode=yes $vmTarget "tar -xf /tmp/$tarName -C /home/bzt/backupzit"
if ($LASTEXITCODE -ne 0) { throw "tar -xf auf der VM fehlgeschlagen" }
& ssh -o BatchMode=yes $vmTarget "printf '%s' $commit > /home/bzt/backupzit/.bzt-source-commit"
if ($LASTEXITCODE -ne 0) { throw "Stamp-Datei konnte nicht geschrieben werden" }
$stamp = ((& ssh -o BatchMode=yes $vmTarget 'cat /home/bzt/backupzit/.bzt-source-commit') | Select-Object -First 1).Trim()
if ($LASTEXITCODE -ne 0) { throw "Stamp-Datei konnte nicht gelesen werden" }
if ($stamp -ne $commit) { throw "commit mismatch: host=$commit vm=$stamp" }
Remove-Item -LiteralPath $tarPath -Force -ErrorAction SilentlyContinue

# VM-Schritt: sechs deb/rpm-Pakete (D-03, D-12: NO_MSI/NO_PKG/NO_AGENT_LIST, kein KEY)
$vmOutDir = "/home/bzt/build-out/$Version-$short"
$pkgCmd = "cd /home/bzt/backupzit && NO_MSI=1 NO_PKG=1 NO_AGENT_LIST=1 sh packaging/linux/build-packages.sh '$Version'"
& ssh -o BatchMode=yes $vmTarget $pkgCmd
if ($LASTEXITCODE -ne 0) { throw "build-packages.sh auf der VM fehlgeschlagen" }

# VM-Schritt: Recovery-ISO (D-02, D-03)
$isoCmd = "mkdir -p $vmOutDir && cd $vmOutDir && sudo -n /home/bzt/backupzit/packaging/linux-recovery/build-iso.sh '$Version' /home/bzt/backupzit/bin/linux/backupzit-agent"
& ssh -o BatchMode=yes $vmTarget $isoCmd
if ($LASTEXITCODE -ne 0) { throw "build-iso.sh auf der VM fehlgeschlagen" }

# Rueckgabe Host (D-14, D-15, D-16)
$outDir = Join-Path $OutRoot "$Version-$short"
New-Item -ItemType Directory -Force $outDir | Out-Null

$artifacts = New-Object System.Collections.ArrayList

function Add-LocalArtifact {
    param([string]$Name)
    $path = Join-Path $outDir $Name
    if (-not (Test-Path -LiteralPath $path)) { throw "Artefakt fehlt oder ist leer: $Name" }
    if ((Get-Item -LiteralPath $path).Length -le 0) { throw "Artefakt fehlt oder ist leer: $Name" }
    [void]$artifacts.Add($Name)
}

if (-not (Test-Path -LiteralPath $msiPath)) { throw "Artefakt fehlt oder ist leer: $msiName" }
Copy-Item -LiteralPath $msiPath -Destination (Join-Path $outDir $msiName) -Force
Add-LocalArtifact $msiName

$vmDistFiles = @(
    "backupzit-agent_${Version}_amd64.deb",
    "backupzit-repo_${Version}_amd64.deb",
    "backupzit-server_${Version}_amd64.deb",
    "backupzit-agent-${Version}-1.x86_64.rpm",
    "backupzit-repo-${Version}-1.x86_64.rpm",
    "backupzit-server-${Version}-1.x86_64.rpm"
)
foreach ($f in $vmDistFiles) {
    & scp -o BatchMode=yes "${vmTarget}:/home/bzt/backupzit/dist/$f" (Join-Path $outDir $f)
    if ($LASTEXITCODE -ne 0) { throw "Artefakt fehlt oder ist leer: $f" }
    Add-LocalArtifact $f
}
$isoName = "backupzit-recovery-linux-$Version.iso"
& scp -o BatchMode=yes "${vmTarget}:$vmOutDir/$isoName" (Join-Path $outDir $isoName)
if ($LASTEXITCODE -ne 0) { throw "Artefakt fehlt oder ist leer: $isoName" }
Add-LocalArtifact $isoName

# SHA256SUMS.txt (UTF-8 ohne BOM, PS 5.1)
$lines = foreach ($name in $artifacts) {
    $sha = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $outDir $name)).Hash.ToLower()
    '{0}  {1}' -f $sha, $name
}
[IO.File]::WriteAllLines((Join-Path $outDir 'SHA256SUMS.txt'), [string[]]$lines, (New-Object Text.UTF8Encoding($false)))

Write-Host "build complete: $outDir"
exit 0
