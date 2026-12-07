# Release lab: Hyper-V on Windows

Before a release the Hyper-V backup path is checked on a real Windows host, because the slow and fragile parts (checkpoints, VHD attach, restore of VMs) only exist there. `tools/hvlab/hvlab.ps1` makes the run repeatable: same VMs, same cases, a report, and a pass/fail exit code.

## What you need

- A Hyper-V host (Windows Server 2022/2025 or Windows 11 Pro), elevated PowerShell, about 40 GB free on a fast disk.
- `backupzit-agent.exe` built from the commit under test: `GOOS=windows go build -o backupzit-agent.exe ./cmd/backupzit-agent`.
- This folder (`tools/hvlab`) on the host. Reference host so far: `winsrv2025` (Windows Server 2025, 4 cores, 32 GB, SATA SSD).

## Run

```powershell
.\tools\hvlab\hvlab.ps1 -Step all -Exe F:\lab\backupzit-agent.exe -Work F:\lab
```

Steps: `vms` creates the lab VMs once (`hvl-tiny` with one 100 MB disk; `hvl-m1`..`hvl-m3` with two 8 GB dynamic disks holding `-DataMB` of random data each, 256 MB RAM, Gen 2, no Secure Boot); `bench` and `fail` can be run alone. Everything lives under `-Work`; only Hyper-V objects named `hvl-*` are touched. The throw-away repository password is set by the script.

The report is written to `<Work>\results\<date>.md` and `.json`. Attach the `.md` to the release checklist. Exit code 0 means every failure case passed and no benchmark is more than `-Tolerance` percent (default 25) below the baseline.

## Performance baseline

`bench` backs up and restores three cases (`tiny`, `m1` = one VM with two disks, `m123` = three VMs), `-Reps` times each (default 3, fresh repository per run), and reports the median seconds and MB/s. `tools/hvlab/baseline.json` holds the reference numbers; it does not exist until the first run on the reference host:

```powershell
.\tools\hvlab\hvlab.ps1 -Step bench -Exe ... -Work ... -UpdateBaseline
```

Commit the file together with the host and hardware it came from. Compare only runs on the same host. For orientation: on Linux the CPU part (disk image backup/restore without Hyper-V) runs around 700 MB/s backup and 2 GB/s restore, so a much lower Windows figure points at Windows-side overhead (checkpoint, VHD handling, sequential per-VM work), not at the data path.

## Failure cases

| Case | What is checked |
|---|---|
| F1 | The first 16 MB of the data file change in place; a second (incremental) backup works and the restored disk holds the same file content |
| F2 | A running VM is backed up; no checkpoint or `.avhdx` is left |
| F3 | The agent is killed 9 s into a backup; the next backup succeeds and `check` passes (the killed CLI run's checkpoint stays by design: only the agent service tracks and removes it; the lab removes it) |
| F4 | The repository volume (400 MB) runs full: the backup fails with an error and leaves nothing behind |
| F5 | Restore refuses an existing VM name and a missing drive; `--overwrite` replaces the VM |
| F6 | Restore onto a full volume fails and leaves no half-restored VM |

## Status

The script has run end to end on the reference host: the benchmark and failure cases F1 to F6 pass, and `baseline.json` holds the first baseline (3 runs per case, median).

Reference host: `winsrv2025`, Windows Server 2025 Standard, Intel Xeon E3-1231 v3 (8 logical CPUs), 32 GB RAM, SATA SSDs, lab data on `F:`. Baseline: `tiny` 23 MB/s backup, 22 MB/s restore; `m1` 179 / 201; `m123` 182 / 202.

Notes from the first run:

- The run takes about 30 minutes. Start it as a scheduled task or in a local console, not in an SSH session that may drop.
- A CLI run that is killed (F3) leaves its checkpoint; only the agent service tracks and removes such checkpoints. The lab removes it after the case.
- After a normal backup, Hyper-V merges the differencing disks a few seconds after the checkpoint is gone; the lab waits for that before it counts leftovers.
- `restore --overwrite` moves the VM's disks to the given folder and leaves the old disks behind; the lab uses `<Work>/overwrite` and deletes the orphans.
