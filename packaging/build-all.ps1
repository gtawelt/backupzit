#requires -Version 5.1
<#
  Orchestriert Bau und Rueckgabe auf winsrv2025 (Host + Linux-Build-VM bzt-build).

    .\packaging\build-all.ps1 [-Version 0.76.0-gtawelt.1] [-OnlyHost | -OnlyVm]

  PS 5.1-kompatibel (kein &&, kein ||, kein Ternary, kein ??).
  Kein Signieren, keine Tests im Bau-Lauf.
  Fail fast: erster Fehler bricht mit Exit-Code 1 und "ERROR: <Schritt>: <Meldung>" ab.
  Der Lauf liest nur den Checkpointstand (Get-VMSnapshot); er legt keine
  Checkpoints an, setzt nicht zurueck und loescht nichts.
#>
param(
    [string]$Version,
    [switch]$OnlyHost,
    [switch]$OnlyVm,
    [string]$RepoPath = 'F:\src\backupzit',
    [string]$VmUser = 'bzt',
    [string]$VmHost = $env:BZT_BUILD_VM_HOST,
    [string]$OutRoot = 'F:\bzt\build-out'
)
$ErrorActionPreference = 'Stop'

$script:CurrentStep = 'init'
$script:Steps = New-Object System.Collections.ArrayList
$script:StepWatch = New-Object System.Diagnostics.Stopwatch
$script:HostGo = ''
$script:VmGo = ''

function Invoke-External {
    param(
        [Parameter(Mandatory = $true)][string]$Exe,
        [Parameter(Mandatory = $true)][string[]]$Arguments,
        [string]$WorkDir = '',
        [switch]$Quiet
    )
    # Externe Programme (ssh, scp, git, go, powershell) laufen ueber eine
    # temporaere cmd-Batch mit Dateiumleitung. Grund: Windows-OpenSSH haengt in
    # einer konsolenlosen sshd-Sitzung, wenn ssh/scp seine Ausgabe direkt in eine
    # PowerShell-Variable schreibt ($x = & ssh ...). cmd-Umleitung in eine Datei
    # funktioniert und liefert den echten Exit-Code. PS 5.1-kompatibel.
    # stdin bekommt zusaetzlich '< NUL' (sofortiges EOF): ohne das bleibt eine
    # ssh-Sitzung zu einem long-running Remote-Kommando (z. B. build-packages.sh)
    # auch nach dessen normalem Ende offen, weil sie auf stdin-EOF wartet
    # (15.12.2026 live beobachtet: Pakete fertig, ssh hing noch 30 min).
    $id = [guid]::NewGuid().ToString('N')
    $tmpOut = Join-Path $env:TEMP "bzt-out-$id.txt"
    $tmpBat = Join-Path $env:TEMP "bzt-run-$id.cmd"
    $argLine = ''
    foreach ($a in $Arguments) {
        $s = [string]$a
        if ($s -match '[\s"]') { $s = '"' + ($s -replace '"', '\"') + '"' }
        if ($argLine.Length -gt 0) { $argLine = $argLine + ' ' }
        $argLine = $argLine + $s
    }
    $exeQ = $Exe
    if ($exeQ -match '[\s"]') { $exeQ = '"' + $exeQ + '"' }
    $batLines = New-Object System.Collections.ArrayList
    [void]$batLines.Add('@echo off')
    if ($WorkDir) { [void]$batLines.Add('cd /d "' + $WorkDir + '"') }
    [void]$batLines.Add($exeQ + ' ' + $argLine + ' < NUL > "' + $tmpOut + '" 2>&1')
    [void]$batLines.Add('exit /b %ERRORLEVEL%')
    [IO.File]::WriteAllLines($tmpBat, [string[]]$batLines.ToArray(), (New-Object Text.UTF8Encoding($false)))
    & cmd /c $tmpBat
    $code = $LASTEXITCODE
    $out = @()
    if (Test-Path -LiteralPath $tmpOut) {
        $out = @(Get-Content -LiteralPath $tmpOut -Encoding UTF8)
        Remove-Item -LiteralPath $tmpOut -Force -ErrorAction SilentlyContinue
    }
    Remove-Item -LiteralPath $tmpBat -Force -ErrorAction SilentlyContinue
    if (-not $Quiet) {
        foreach ($line in $out) { Write-Host $line }
    }
    return [pscustomobject]@{ ExitCode = $code; Output = $out }
}

function Add-LocalArtifact {
    param([string]$OutDir, [System.Collections.ArrayList]$List, [string]$Name)
    $path = Join-Path $OutDir $Name
    if (-not (Test-Path -LiteralPath $path)) { throw "Artefakt fehlt oder ist leer: $Name" }
    if ((Get-Item -LiteralPath $path).Length -le 0) { throw "Artefakt fehlt oder ist leer: $Name" }
    [void]$List.Add($Name)
}

function Start-Step {
    param([string]$Name)
    $script:CurrentStep = $Name
    $script:StepWatch = [System.Diagnostics.Stopwatch]::StartNew()
}

function Stop-Step {
    param([string]$Status = 'ok')
    $script:StepWatch.Stop()
    $seconds = [math]::Round($script:StepWatch.Elapsed.TotalSeconds, 2)
    [void]$script:Steps.Add([pscustomobject]@{ name = $script:CurrentStep; status = $Status; seconds = $seconds })
}

try {
    # Parameterpruefung vor jedem ssh/scp-Aufruf (T-1-04)
    Start-Step 'parameter'
    if ($OnlyHost -and $OnlyVm) { throw "OnlyHost and OnlyVm are mutually exclusive" }
    if (-not $VmHost) { $VmHost = '192.168.0.175' }
    $vmTarget = "$VmUser@$VmHost"
    if ($VmHost -notmatch '^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$') { throw "ungueltiger VmHost: $VmHost" }
    if ($VmUser -notmatch '^[A-Za-z0-9._-]+$') { throw "ungueltiger VmUser: $VmUser" }
    Stop-Step

    # Version aus exaktem Git-Tag oder Parameter, MSI-Schema (D-09)
    Start-Step 'version'
    if (-not $Version) {
        $tagRes = Invoke-External 'git' @('-C', $RepoPath, 'describe', '--tags', '--exact-match', 'HEAD') -Quiet
        $tag = @($tagRes.Output | Where-Object { $_ -and ($_ -notmatch '^\s*fatal:') })
        if ($tagRes.ExitCode -ne 0 -or $tag.Count -eq 0) { throw "exact tag required: pass -Version" }
        $Version = ([string]$tag[0]).Trim()
        if ($Version.StartsWith('v')) { $Version = $Version.Substring(1) }
    }
    if ($Version -notmatch '^(\d+)\.(\d+)\.(\d+)(-gtawelt\.(\d+))?$') { throw "Version must start with major.minor.patch, got '$Version'" }
    $major = [int]$Matches[1]; $minor = [int]$Matches[2]; $patch = [int]$Matches[3]
    $serial = 0
    if ($Version -match '-gtawelt\.(\d+)$') { $serial = [int]$Matches[1] }
    if ($major -gt 255 -or $minor -gt 255 -or $patch -gt 655 -or $serial -gt 99) { throw "Version '$Version' does not fit an MSI version (major, minor <= 255, patch <= 655, serial <= 99)" }
    Stop-Step

    # Vorabchecks der Werkzeuge (D-06)
    Start-Step 'precheck'
    $hostGoExe = 'C:\Program Files\Go\bin\go.exe'
    $hostDotnet = 'C:\Program Files\dotnet\dotnet.exe'
    $hostWix = Join-Path $env:USERPROFILE '.dotnet\tools\wix.exe'
    if (-not (Test-Path -LiteralPath $hostGoExe)) { throw "Werkzeug fehlt auf dem Host: go" }
    if (-not (Test-Path -LiteralPath $hostDotnet)) { throw "Werkzeug fehlt auf dem Host: dotnet" }
    if (-not (Test-Path -LiteralPath $hostWix)) { throw "Werkzeug fehlt auf dem Host: wix" }
    foreach ($tool in @('git', 'ssh', 'scp')) {
        if (-not (Get-Command $tool -ErrorAction SilentlyContinue)) { throw "Werkzeug fehlt auf dem Host: $tool" }
    }
    $vmCheck = 'for t in go gcc qemu-img live-build xorriso rpmbuild dpkg-deb; do command -v $t >/dev/null || { echo MISSING:$t; exit 1; }; done'
    $vmCheckRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, $vmCheck) -Quiet
    if ($vmCheckRes.ExitCode -ne 0) {
        $missing = 'unbekannt'
        foreach ($line in @($vmCheckRes.Output)) {
            if ([string]$line -match '^MISSING:(.+)$') { $missing = $Matches[1] }
        }
        throw "Werkzeug fehlt auf der VM: $missing"
    }

    # Tatsaechlich verwendete Go-Toolchain festhalten (fuer den Bericht)
    $hostGoRes = Invoke-External $hostGoExe @('env', 'GOVERSION') -Quiet
    if ($hostGoRes.ExitCode -ne 0) { throw "go env GOVERSION auf dem Host fehlgeschlagen" }
    $script:HostGo = ([string](@($hostGoRes.Output) | Select-Object -First 1)).Trim()
    $vmGoRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, 'go env GOVERSION') -Quiet
    if ($vmGoRes.ExitCode -ne 0) { throw "go env GOVERSION auf der VM fehlgeschlagen" }
    $script:VmGo = ([string](@($vmGoRes.Output) | Select-Object -First 1)).Trim()
    Stop-Step

    # Commit-Gate: Host-HEAD muss dem VM-HEAD entsprechen (D-07)
    Start-Step 'commit-gate'
    $commitRes = Invoke-External 'git' @('-C', $RepoPath, 'rev-parse', 'HEAD') -Quiet
    if ($commitRes.ExitCode -ne 0) { throw "git rev-parse HEAD auf dem Host fehlgeschlagen" }
    $commit = ([string](@($commitRes.Output) | Select-Object -First 1)).Trim()
    $short = $commit.Substring(0, 8)
    $vmCommitRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, 'git -C /home/bzt/backupzit rev-parse HEAD') -Quiet
    if ($vmCommitRes.ExitCode -ne 0) { throw "git rev-parse HEAD auf der VM fehlgeschlagen" }
    $vmCommit = ([string](@($vmCommitRes.Output) | Select-Object -First 1)).Trim()
    if ($vmCommit -ne $commit) { throw "commit mismatch: host=$commit vm=$vmCommit" }
    Stop-Step

    # Host-Schritte (D-03, D-12); -OnlyVm ueberspringt sie
    if (-not $OnlyVm) {
        Start-Step 'host-go-build'
        $goBuildRes = Invoke-External $hostGoExe @('build', './...') -WorkDir $RepoPath
        if ($goBuildRes.ExitCode -ne 0) { throw "go build failed" }
        Stop-Step

        Start-Step 'host-msi'
        $msiScript = Join-Path $RepoPath 'packaging\windows\build-msi.ps1'
        $msiRes = Invoke-External 'powershell' @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $msiScript, '-Version', $Version)
        if ($msiRes.ExitCode -ne 0) { throw "build-msi.ps1 failed" }
        Stop-Step
    }
    $msiName = "backupzit-agent-$Version-x64.msi"
    $msiPath = Join-Path $RepoPath "dist\$msiName"

    # VM-Schritte (D-03, D-12, D-13); -OnlyHost ueberspringt sie
    $vmOutDir = "/home/bzt/build-out/$Version-$short"
    if (-not $OnlyHost) {
        Start-Step 'source-transfer'
        $tarName = "backupzit-src-$short.tar"
        $tarPath = Join-Path $env:TEMP $tarName
        $archiveRes = Invoke-External 'git' @('-C', $RepoPath, 'archive', '--format=tar', '-o', $tarPath, $commit) -Quiet
        if ($archiveRes.ExitCode -ne 0) { throw "git archive failed" }
        $scpTarRes = Invoke-External 'scp' @('-o', 'BatchMode=yes', $tarPath, "${vmTarget}:/tmp/$tarName") -Quiet
        if ($scpTarRes.ExitCode -ne 0) { throw "scp Quellarchiv fehlgeschlagen" }
        $untarRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, "tar -xf /tmp/$tarName -C /home/bzt/backupzit") -Quiet
        if ($untarRes.ExitCode -ne 0) { throw "tar -xf auf der VM fehlgeschlagen" }
        $stampWriteRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, "echo $commit > /home/bzt/backupzit/.bzt-source-commit") -Quiet
        if ($stampWriteRes.ExitCode -ne 0) { throw "Stamp-Datei konnte nicht geschrieben werden" }
        $stampRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, 'cat /home/bzt/backupzit/.bzt-source-commit') -Quiet
        if ($stampRes.ExitCode -ne 0) { throw "Stamp-Datei konnte nicht gelesen werden" }
        $stamp = ([string](@($stampRes.Output) | Select-Object -First 1)).Trim()
        if ($stamp -ne $commit) { throw "commit mismatch: host=$commit vm=$stamp" }
        Remove-Item -LiteralPath $tarPath -Force -ErrorAction SilentlyContinue
        Stop-Step

        Start-Step 'vm-packages'
        # Ausgabe der langen Remote-Schritte in eine VM-Datei umleiten und
        # danach nur den Schwanz zurueckgeben: ein Hintergrundkind des
        # Remote-Kommandos haelt sonst den ssh-Channel offen und der Host
        # wartet endlos, auch wenn der Bau selbst fertig ist (beob. 15.12.2026).
        # grep am Ende gibt den echten Exit-Status des Baus als ssh-Exitcode zurueck.
        $pkgCmd = "cd /home/bzt/backupzit && (NO_MSI=1 NO_PKG=1 NO_AGENT_LIST=1 sh packaging/linux/build-packages.sh '$Version' > /tmp/bzt-pkg.log 2>&1; echo EXIT:`$? >> /tmp/bzt-pkg.log); tail -n 20 /tmp/bzt-pkg.log; grep -qx EXIT:0 /tmp/bzt-pkg.log"
        $pkgRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, $pkgCmd)
        if ($pkgRes.ExitCode -ne 0) { throw "build-packages.sh auf der VM fehlgeschlagen" }
        Stop-Step

        Start-Step 'vm-iso'
        # build-iso.sh ist im Git nicht ausfuehrbar (100644) und wird daher per sh gestartet.
        $isoCmd = "mkdir -p $vmOutDir && cd $vmOutDir && (sudo -n sh /home/bzt/backupzit/packaging/linux-recovery/build-iso.sh '$Version' /home/bzt/backupzit/bin/linux/backupzit-agent > /tmp/bzt-iso.log 2>&1; echo EXIT:`$? >> /tmp/bzt-iso.log); tail -n 20 /tmp/bzt-iso.log; grep -qx EXIT:0 /tmp/bzt-iso.log"
        $isoRes = Invoke-External 'ssh' @('-o', 'BatchMode=yes', $vmTarget, $isoCmd)
        if ($isoRes.ExitCode -ne 0) { throw "build-iso.sh auf der VM fehlgeschlagen" }
        Stop-Step
    }

    # Rueckgabe Host (D-14, D-15, D-16)
    Start-Step 'collect-artifacts'
    $outDir = Join-Path $OutRoot "$Version-$short"
    New-Item -ItemType Directory -Force $outDir | Out-Null

    $artifacts = New-Object System.Collections.ArrayList

    if (-not $OnlyVm) {
        if (-not (Test-Path -LiteralPath $msiPath)) { throw "Artefakt fehlt oder ist leer: $msiName" }
        if ((Get-Item -LiteralPath $msiPath).Length -le 0) { throw "Artefakt fehlt oder ist leer: $msiName" }
        Copy-Item -LiteralPath $msiPath -Destination (Join-Path $outDir $msiName) -Force
        Add-LocalArtifact $outDir $artifacts $msiName
    }

    if (-not $OnlyHost) {
        $vmDistFiles = @(
            "backupzit-agent_${Version}_amd64.deb",
            "backupzit-repo_${Version}_amd64.deb",
            "backupzit-server_${Version}_amd64.deb",
            "backupzit-agent-${Version}-1.x86_64.rpm",
            "backupzit-repo-${Version}-1.x86_64.rpm",
            "backupzit-server-${Version}-1.x86_64.rpm"
        )
        foreach ($f in $vmDistFiles) {
            $scpRes = Invoke-External 'scp' @('-o', 'BatchMode=yes', "${vmTarget}:/home/bzt/backupzit/dist/$f", (Join-Path $outDir $f)) -Quiet
            if ($scpRes.ExitCode -ne 0) { throw "Artefakt fehlt oder ist leer: $f" }
            Add-LocalArtifact $outDir $artifacts $f
        }
        $isoName = "backupzit-recovery-linux-$Version.iso"
        $scpIsoRes = Invoke-External 'scp' @('-o', 'BatchMode=yes', "${vmTarget}:$vmOutDir/$isoName", (Join-Path $outDir $isoName)) -Quiet
        if ($scpIsoRes.ExitCode -ne 0) { throw "Artefakt fehlt oder ist leer: $isoName" }
        Add-LocalArtifact $outDir $artifacts $isoName
    }

    $artifactsInfo = @()
    foreach ($name in $artifacts) {
        $path = Join-Path $outDir $name
        $fi = Get-Item -LiteralPath $path
        $artifactsInfo += [pscustomobject]@{
            name   = $name
            path   = $name
            size   = $fi.Length
            sha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLower()
        }
    }

    # SHA256SUMS.txt (UTF-8 ohne BOM, PS 5.1)
    $shaLines = foreach ($a in $artifactsInfo) { '{0}  {1}' -f $a.sha256, $a.name }
    $utf8NoBom = New-Object Text.UTF8Encoding($false)
    [IO.File]::WriteAllLines((Join-Path $outDir 'SHA256SUMS.txt'), [string[]]$shaLines, $utf8NoBom)
    Stop-Step

    # Checkpointstand nur lesen (D-24, T-1-09): keine Checkpoints anlegen, aendern oder loeschen
    Start-Step 'checkpoint'
    $checkpointSnapshots = @()
    try {
        $snaps = @(Get-VMSnapshot -VMName 'bzt-build' -ErrorAction SilentlyContinue | Where-Object { $_.Name -like 'build-vm-ready-*' })
        foreach ($s in $snaps) {
            $checkpointSnapshots += [pscustomobject]@{
                name    = [string]$s.Name
                created = $s.CreationTime.ToString('o')
            }
        }
    } catch {
        $checkpointSnapshots = @()
    }
    $checkpointWarning = ''
    if ($checkpointSnapshots.Count -eq 0) {
        $checkpointWarning = 'WARN: kein build-vm-ready-*-Checkpoint auf bzt-build'
        Write-Host $checkpointWarning
    }
    Stop-Step

    # Laufbericht (D-08)
    Start-Step 'report'
    $report = [ordered]@{
        version              = $Version
        commit               = $commit
        host_go              = $script:HostGo
        vm_go                = $script:VmGo
        vm_host              = $VmHost
        checkpoint_snapshots = @($checkpointSnapshots)
        checkpoint_warning   = $checkpointWarning
        steps                = @($script:Steps)
        artifacts            = @($artifactsInfo)
    }
    [IO.File]::WriteAllText((Join-Path $outDir 'build-report.json'), ($report | ConvertTo-Json -Depth 6), $utf8NoBom)

    $md = New-Object System.Collections.ArrayList
    [void]$md.Add('# Build Report')
    [void]$md.Add('')
    [void]$md.Add("- **Version:** $Version")
    [void]$md.Add("- **Commit:** $commit")
    [void]$md.Add("- **Host-Go:** $($script:HostGo)")
    [void]$md.Add("- **VM-Go:** $($script:VmGo)")
    [void]$md.Add("- **VM-Host:** $VmHost")
    [void]$md.Add('')
    [void]$md.Add('## Schritte')
    [void]$md.Add('')
    [void]$md.Add('| Schritt | Status | Dauer (s) |')
    [void]$md.Add('|---|---|---|')
    foreach ($s in $script:Steps) {
        [void]$md.Add("| $($s.name) | $($s.status) | $($s.seconds) |")
    }
    [void]$md.Add('')
    [void]$md.Add('## Artefakte')
    [void]$md.Add('')
    [void]$md.Add('| Datei | Pfad | Groesse (Byte) | SHA-256 |')
    [void]$md.Add('|---|---|---|---|')
    foreach ($a in $artifactsInfo) {
        [void]$md.Add("| $($a.name) | $($a.path) | $($a.size) | $($a.sha256) |")
    }
    [void]$md.Add('')
    [void]$md.Add('## Checkpoints')
    [void]$md.Add('')
    if ($checkpointSnapshots.Count -gt 0) {
        [void]$md.Add('| Name | Erstellt |')
        [void]$md.Add('|---|---|')
        foreach ($c in $checkpointSnapshots) {
            [void]$md.Add("| $($c.name) | $($c.created) |")
        }
    } else {
        [void]$md.Add($checkpointWarning)
    }
    [IO.File]::WriteAllLines((Join-Path $outDir 'build-report.md'), [string[]]$md, $utf8NoBom)
    Stop-Step

    Write-Host "build complete: $outDir"
    exit 0
} catch {
    [Console]::Error.WriteLine("ERROR: ${script:CurrentStep}: $($_.Exception.Message)")
    exit 1
}
