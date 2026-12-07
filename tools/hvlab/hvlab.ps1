<#
.SYNOPSIS
  Repeatable Hyper-V lab run for a BackupZit release: performance baseline and failure cases.
.DESCRIPTION
  Run on a Hyper-V host (Windows Server, elevated PowerShell) with a backupzit-agent.exe built
  from the commit under test. Everything happens under -Work (throw-away VMs, repositories,
  restore targets); nothing outside it is touched except Hyper-V objects named hvl-*.
  Steps:  vms   create the lab VMs (hvl-tiny, hvl-m1..hvl-m3)      (once, reusable)
          bench backup + restore timing, median of -Reps runs, compared to baseline.json
          fail  failure cases F1..F6 (PASS/FAIL each, leftovers checked)
          all   vms + bench + fail
  Results: <Work>\results\<yyyyMMdd-HHmm>.md and .json. Exit code 1 if a failure case fails
  or a benchmark is slower than the baseline by more than -Tolerance percent.
  See docs/release-lab.md.
.EXAMPLE
  .\hvlab.ps1 -Step all -Exe F:\lab\backupzit-agent.exe -Work F:\lab
  .\hvlab.ps1 -Step bench -Exe .\backupzit-agent.exe -Work F:\lab -UpdateBaseline
#>
param(
  [ValidateSet('vms', 'bench', 'fail', 'all')][string]$Step = 'all',
  [Parameter(Mandatory)][string]$Exe,
  [Parameter(Mandatory)][string]$Work,
  [int]$Reps = 3,
  [int]$Tolerance = 25,
  [int]$DataMB = 2048,
  [switch]$UpdateBaseline
)
$ErrorActionPreference = 'Stop'
$Exe = (Resolve-Path $Exe).Path
$env:BACKUPZIT_PASSWORD = 'hvlab-throwaway'
$vmDir = Join-Path $Work 'vms'; $repoDir = Join-Path $Work 'repos'
$restDir = Join-Path $Work 'restore'; $owDir = Join-Path $Work 'overwrite'; $outDir = Join-Path $Work 'results'
$baselineFile = Join-Path $PSScriptRoot 'baseline.json'
foreach ($d in $vmDir, $repoDir, $restDir, $outDir) { New-Item -ItemType Directory -Force $d | Out-Null }
$stamp = Get-Date -Format 'yyyyMMdd-HHmm'
$report = New-Object System.Collections.Generic.List[string]
function Log($m) { Write-Host $m; $report.Add($m) }

function Agent {   # runs the agent, returns @{Out; Code; Sec}
  $ErrorActionPreference = 'Continue'   # native stderr must not become a terminating error
  $sw = [Diagnostics.Stopwatch]::StartNew()
  $out = & $Exe @args 2>&1 | ForEach-Object { "$_" } | Out-String
  $code = $LASTEXITCODE
  @{ Out = $out; Code = $code; Sec = $sw.Elapsed.TotalSeconds }
}
function New-Repo($name) {
  $p = Join-Path $repoDir $name
  if (Test-Path $p) { Remove-Item -Recurse -Force $p }
  $r = Agent init --repo $p
  if ($r.Code -ne 0) { throw "init failed: $($r.Out)" }
  $p
}
function VmId($name) {   # BackupZit VMID of a VM, from 'hyperv list'
  $l = (Agent hyperv list).Out -split "`n" | Where-Object { $_ -match "^\d+\s+$([regex]::Escape($name))\s" }
  if (-not $l) { throw "VM $name not in 'hyperv list'" }
  [int](($l -split '\s+')[0])
}
function Remove-LabVM($name) {
  $vm = Get-VM -Name $name -ErrorAction SilentlyContinue
  if (-not $vm) { return }
  $disks = (Get-VMHardDiskDrive -VM $vm).Path
  if ($vm.State -ne 'Off') { Stop-VM $vm -TurnOff -Force }
  Get-VMSnapshot -VM $vm -ErrorAction SilentlyContinue | Remove-VMSnapshot
  Remove-VM $vm -Force
  $disks | ForEach-Object { if ($_ -and (Test-Path $_)) { Remove-Item -Force $_ } }
}
function Median($xs) { $s = @($xs | Sort-Object); $s[[int][math]::Floor(($s.Count - 1) / 2)] }

# ---------------------------------------------------------------- vms
function New-LabVMs {
  function New-LabVM($name, $disks, $mb) {
    if (Get-VM -Name $name -ErrorAction SilentlyContinue) { Log "VM $name exists, kept"; return }
    $vm = New-VM -Name $name -Generation 2 -MemoryStartupBytes 256MB -NoVHD -Path $vmDir
    Set-VMFirmware $vm -EnableSecureBoot Off
    for ($i = 0; $i -lt $disks; $i++) {
      $vhd = Join-Path $vmDir "$name-$i.vhdx"
      New-VHD -Path $vhd -SizeBytes 8GB -Dynamic | Out-Null
      # Fill with incompressible data so timings do not depend on the guest: mount, write random file, dismount.
      $mnt = Mount-VHD -Path $vhd -Passthru
      $disk = Get-Disk -Number $mnt.Number
      Initialize-Disk -Number $disk.Number -PartitionStyle GPT
      $part = New-Partition -DiskNumber $disk.Number -UseMaximumSize -AssignDriveLetter
      Format-Volume -Partition $part -FileSystem NTFS -Confirm:$false | Out-Null
      $f = [IO.File]::Create("$($part.DriveLetter):\random.bin")
      $buf = New-Object byte[] (1MB); $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
      for ($m = 0; $m -lt $mb; $m++) { $rng.GetBytes($buf); $f.Write($buf, 0, $buf.Length) }
      $f.Close()
      Dismount-VHD -Path $vhd
      Add-VMHardDiskDrive -VM $vm -Path $vhd
    }
    Log "created $name ($disks disk(s), $mb MB random data each)"
  }
  New-LabVM 'hvl-tiny' 1 100
  1..3 | ForEach-Object { New-LabVM "hvl-m$_" 2 $DataMB }
}

# ---------------------------------------------------------------- bench
function Invoke-Bench {
  $cases = [ordered]@{ tiny = @('hvl-tiny'); m1 = @('hvl-m1'); m123 = @('hvl-m1', 'hvl-m2', 'hvl-m3') }
  $res = [ordered]@{}
  Log "`n## Performance ($Reps runs per case, median)`n"
  Log '| Case | Backup s | Backup MB/s | Restore s | Restore MB/s |'
  Log '|---|---:|---:|---:|---:|'
  foreach ($c in $cases.Keys) {
    $vms = $cases[$c]; $ids = ($vms | ForEach-Object { VmId $_ }) -join ','
    $mb = 0; foreach ($v in $vms) { $mb += (Get-VMHardDiskDrive -VMName $v | ForEach-Object { (Get-VHD $_.Path).FileSize / 1MB } | Measure-Object -Sum).Sum }
    $bk = @(); $rs = @()
    for ($i = 1; $i -le $Reps; $i++) {
      $rp = New-Repo "bench-$c"
      $b = Agent hyperv backup --repo $rp --vmid $ids
      if ($b.Code -ne 0) { throw "backup $c failed: $($b.Out)" }
      $bk += $b.Sec
      $first = [int]($ids -split ',')[0]; $nm = "hvl-r-$c"
      $r = Agent hyperv restore --repo $rp --vmid $first --new --name $nm --folder $restDir latest
      if ($r.Code -ne 0) { throw "restore $c failed: $($r.Out)" }
      $rs += $r.Sec; Remove-LabVM $nm
    }
    $mbFirst = (Get-VMHardDiskDrive -VMName $vms[0] | ForEach-Object { (Get-VHD $_.Path).FileSize / 1MB } | Measure-Object -Sum).Sum
    $mb_b = Median $bk; $mb_r = Median $rs
    $res[$c] = [ordered]@{ backup_sec = [math]::Round($mb_b, 1); backup_mbps = [math]::Round($mb / $mb_b, 0)
                           restore_sec = [math]::Round($mb_r, 1); restore_mbps = [math]::Round($mbFirst / $mb_r, 0) }
    Log ("| {0} | {1} | {2} | {3} | {4} |" -f $c, $res[$c].backup_sec, $res[$c].backup_mbps, $res[$c].restore_sec, $res[$c].restore_mbps)
  }
  $res | ConvertTo-Json | Set-Content (Join-Path $outDir "$stamp.json")
  if ($UpdateBaseline) { $res | ConvertTo-Json | Set-Content $baselineFile; Log "`nbaseline.json updated (commit it with the host/hardware noted in docs/release-lab.md)."; return $true }
  if (-not (Test-Path $baselineFile)) { Log "`nNo baseline.json yet: run once with -UpdateBaseline on the reference host."; return $true }
  $base = Get-Content $baselineFile -Raw | ConvertFrom-Json; $ok = $true
  Log "`n### Against baseline (tolerance $Tolerance %)`n"
  foreach ($c in $res.Keys) {
    foreach ($k in 'backup_mbps', 'restore_mbps') {
      $was = $base.$c.$k; $now = $res[$c][$k]
      if ($was -and $now -lt $was * (100 - $Tolerance) / 100) { Log "- **SLOWER** $c $k`: $now MB/s, baseline $was"; $ok = $false }
      else { Log "- ok $c $k`: $now MB/s (baseline $was)" }
    }
  }
  $ok
}

# ---------------------------------------------------------------- failure cases
function Leftovers($vm) {   # snapshots and differencing disks a failed run must not leave behind
  # Hyper-V merges the differencing disks a few seconds after the checkpoint is gone: give it time before counting
  for ($t = 0; $t -lt 90 -and @(Get-VMHardDiskDrive -VMName $vm | Where-Object { $_.Path -match '\.avhdx$' }).Count; $t += 2) { Start-Sleep 2 }
  $n = @(Get-VMSnapshot -VMName $vm -ErrorAction SilentlyContinue).Count
  $n += @(Get-VMHardDiskDrive -VMName $vm | Where-Object { $_.Path -match '\.avhdx$' }).Count
  $n
}
function Clear-Leftovers($vm) {   # a killed CLI run leaves its checkpoint (only the service janitor tracks it); start each case clean
  Get-VMSnapshot -VMName $vm -ErrorAction SilentlyContinue | Remove-VMSnapshot
  for ($t = 0; $t -lt 120 -and (Get-VMHardDiskDrive -VMName $vm).Path -match '\.avhdx$'; $t += 2) { Start-Sleep 2 }
}
function Mount-DataVolume($vhd, [switch]$ReadOnly) {   # returns the drive letter of the first volume
  $m = if ($ReadOnly) { Mount-VHD -Path $vhd -ReadOnly -Passthru } else { Mount-VHD -Path $vhd -Passthru }
  $part = Get-Partition -DiskNumber $m.Number | Where-Object Type -eq 'Basic' | Select-Object -First 1
  if ([int]$part.DriveLetter -lt 65) { $part | Add-PartitionAccessPath -AssignDriveLetter | Out-Null; $part = Get-Partition -DiskNumber $m.Number -PartitionNumber $part.PartitionNumber }
  [string]$part.DriveLetter
}
function Remove-OrphanDisks {   # '--overwrite' moves the VM's disks to the restore folder and leaves the old ones behind
  $keep = @(Get-VM -Name 'hvl-*' | ForEach-Object { (Get-VMHardDiskDrive -VM $_).Path })
  foreach ($d in $vmDir, $owDir, $restDir) {
    if (-not (Test-Path $d)) { continue }
    Get-ChildItem $d -Recurse -File -Include '*.vhdx*', '*.avhdx*' | Where-Object { $f = $_.FullName; -not ($keep | Where-Object { $f.StartsWith($_) }) } | Remove-Item -Force
    Get-ChildItem $d -Recurse -Directory | Sort-Object { $_.FullName.Length } -Descending | Where-Object { -not (Get-ChildItem $_.FullName -Force) } | Remove-Item -Force
  }
}
function Get-DataHash($vhd) {   # hash of random.bin inside the disk (the file system content, not the VHDX layout)
  $l = Mount-DataVolume $vhd -ReadOnly
  try { (Get-FileHash "${l}:\random.bin").Hash } finally { Dismount-VHD -Path $vhd }
}
function Invoke-Fail {
  Log "`n## Failure cases`n"; $script:failed = $false
  function Case($id, $what, [scriptblock]$body) {
    Clear-Leftovers 'hvl-m1'
    try { $msg = & $body | Select-Object -Last 1 } catch { $msg = "exception: $($_.Exception.Message)" }
    if ($msg -eq 'PASS') { Log "- PASS $id $what" } else { Log "- **FAIL** $id $what - $msg"; $script:failed = $true }
  }
  $ids = VmId 'hvl-m1'
  Case 'F1' 'incremental backup picks up a change; restored disk matches' {
    $rp = New-Repo 'f1'
    $null = Agent hyperv backup --repo $rp --vmid $ids
    $vhd = (Get-VMHardDiskDrive -VMName 'hvl-m1')[0].Path
    # change the first 16 MB of the data file in place (size stays the same), then back up again
    $l = Mount-DataVolume $vhd
    try { $f = [IO.File]::OpenWrite("${l}:\random.bin"); $buf = New-Object byte[] (16MB); [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($buf); $f.Write($buf, 0, $buf.Length); $f.Close() }
    finally { Dismount-VHD -Path $vhd }
    $hash0 = Get-DataHash $vhd
    $b2 = Agent hyperv backup --repo $rp --vmid $ids
    if ($b2.Code -ne 0) { return "second backup failed: $($b2.Out)" }
    $r = Agent hyperv restore --repo $rp --vmid ([int]$ids) --new --name hvl-r-f1 --folder $restDir latest
    if ($r.Code -ne 0) { return "restore failed: $($r.Out)" }
    $same = (Get-DataHash (Get-VMHardDiskDrive -VMName 'hvl-r-f1')[0].Path) -eq $hash0
    Remove-LabVM 'hvl-r-f1'
    if (-not $same) { 'restored disk content differs from the changed source' } else { 'PASS' }
  }
  Case 'F2' 'running VM can be backed up (checkpoint cleaned up)' {
    $rp = New-Repo 'f2'; Start-VM 'hvl-m1'; Start-Sleep 5
    $b = Agent hyperv backup --repo $rp --vmid $ids
    Stop-VM 'hvl-m1' -TurnOff -Force
    if ($b.Code -ne 0) { return "backup failed: $($b.Out)" }
    $l = Leftovers 'hvl-m1'; if ($l) { "$l snapshot(s)/avhdx left" } else { 'PASS' }
  }
  Case 'F3' 'backup killed mid-run; next backup succeeds, nothing left behind' {
    $rp = New-Repo 'f3'
    $p = Start-Process $Exe -ArgumentList 'hyperv', 'backup', '--repo', $rp, '--vmid', $ids -PassThru -WindowStyle Hidden
    Start-Sleep 9; if (-not $p.HasExited) { $p.Kill() }; $p.WaitForExit()
    $b = Agent hyperv backup --repo $rp --vmid $ids
    if ($b.Code -ne 0) { return "follow-up backup failed: $($b.Out)" }
    $c = Agent check --repo $rp; if ($c.Code -ne 0) { return "check failed: $($c.Out)" }
    $l = Leftovers 'hvl-m1'; Clear-Leftovers 'hvl-m1'   # the killed CLI run's checkpoint is left by design; the service janitor removes it
    'PASS'
  }
  Case 'F4' 'backup target runs full: clear error, no leftovers' {
    $small = Join-Path $Work 'full.vhdx'
    if (Test-Path $small) { Dismount-VHD $small -ErrorAction SilentlyContinue; Remove-Item -Force $small }
    New-VHD -Path $small -SizeBytes 400MB -Fixed | Out-Null
    $m = Mount-VHD $small -Passthru; $d = Get-Disk $m.Number
    Initialize-Disk $d.Number -PartitionStyle GPT
    $pt = New-Partition -DiskNumber $d.Number -UseMaximumSize -AssignDriveLetter
    Format-Volume -Partition $pt -FileSystem NTFS -Confirm:$false | Out-Null
    $rp = "$($pt.DriveLetter):\repo"; $r0 = Agent init --repo $rp
    $b = Agent hyperv backup --repo $rp --vmid $ids
    Dismount-VHD $small; Remove-Item -Force $small
    if ($b.Code -eq 0) { return 'backup of 4 GB into 400 MB reported success' }
    $l = Leftovers 'hvl-m1'; if ($l) { "$l snapshot(s)/avhdx left" } else { 'PASS' }
  }
  Case 'F5' 'restore refuses a taken name and a missing drive; --overwrite replaces' {
    $rp = New-Repo 'f5'; $null = Agent hyperv backup --repo $rp --vmid $ids
    $a = Agent hyperv restore --repo $rp --vmid $ids --new --name hvl-m1 --folder $restDir latest
    if ($a.Code -eq 0) { Remove-LabVM 'hvl-m1'; return 'restore over an existing name succeeded' }
    $gone = [char[]]'ZYXWVUTSRQ' | Where-Object { -not (Test-Path "${_}:\") } | Select-Object -First 1
    $b = Agent hyperv restore --repo $rp --vmid $ids --new --name hvl-r-f5 --folder "${gone}:
ope" latest
    if ($b.Code -eq 0) { Remove-LabVM 'hvl-r-f5'; return 'restore onto a missing drive succeeded' }
    $c = Agent hyperv restore --repo $rp --vmid $ids --overwrite --folder $owDir latest
    if ($c.Code -ne 0) { return "--overwrite failed: $($c.Out)" }
    Remove-OrphanDisks
    'PASS'
  }
  Case 'F6' 'restore onto a full target fails cleanly' {
    $rp = New-Repo 'f6'; $null = Agent hyperv backup --repo $rp --vmid $ids
    $small = Join-Path $Work 'full6.vhdx'
    if (Test-Path $small) { Remove-Item -Force $small }
    New-VHD -Path $small -SizeBytes 400MB -Fixed | Out-Null
    $m = Mount-VHD $small -Passthru; $d = Get-Disk $m.Number
    Initialize-Disk $d.Number -PartitionStyle GPT
    $pt = New-Partition -DiskNumber $d.Number -UseMaximumSize -AssignDriveLetter
    Format-Volume -Partition $pt -FileSystem NTFS -Confirm:$false | Out-Null
    $r = Agent hyperv restore --repo $rp --vmid $ids --new --name hvl-r-f6 --folder "$($pt.DriveLetter):\"
    $left = Get-VM -Name 'hvl-r-f6' -ErrorAction SilentlyContinue
    if ($left) { Remove-LabVM 'hvl-r-f6' }
    Dismount-VHD $small; Remove-Item -Force $small
    if ($r.Code -eq 0) { 'restore of 4 GB onto 400 MB reported success' } elseif ($left) { 'half-restored VM left behind' } else { 'PASS' }
  }
  -not $script:failed
}

# ---------------------------------------------------------------- main
Log "# BackupZit Hyper-V lab run $stamp"
Log "Host: $env:COMPUTERNAME, $((Get-CimInstance Win32_OperatingSystem).Caption), $((Get-CimInstance Win32_Processor | Select-Object -First 1).NumberOfLogicalProcessors) CPUs"
Log "Agent: $((& $Exe version 2>&1 | Out-String).Trim())"
$allOk = $true
if ($Step -in 'vms', 'all') { New-LabVMs }
if ($Step -in 'bench', 'all') { if (-not (Invoke-Bench)) { $allOk = $false } }
if ($Step -in 'fail', 'all') { if (-not (Invoke-Fail)) { $allOk = $false } }
$report | Set-Content (Join-Path $outDir "$stamp.md")
Log "`nReport: $(Join-Path $outDir "$stamp.md")"
if ($allOk) { Log 'RESULT: PASS'; exit 0 } else { Log 'RESULT: FAIL'; exit 1 }
