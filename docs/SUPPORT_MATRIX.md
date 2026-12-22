# Support matrix

Three levels, so nobody has to guess what a "supported" platform means:

- **Tested** – part of the lab checklist in [RELEASING.md](../RELEASING.md) or of CI; a release is not published when it fails there.
- **Untested** – built to work and expected to, but no one checks it before a release. Reports are welcome; fixes are best effort.
- **Not supported** – does not work, or is refused by the program.

macOS is **beta**: it is tested only in part (see below), and what *Tested* means for macOS is limited to what CI and the contributor's Macs cover.

## Console

| System | Status |
|---|---|
| Debian 12+, Ubuntu 22.04+ (x86-64), PostgreSQL 13+ | Tested (lab, CI) |
| AlmaLinux / Rocky Linux 9+ (x86-64) | Untested (package is built) |
| Appliance, container image | Tested (container update and rollback in CI) |
| Other Linux distributions, ARM, Windows or macOS console | Not supported |

## Agents

| System | Status |
|---|---|
| Windows 10, 11, Server 2016+ | Tested (lab) |
| Windows 7 SP1, Server 2008 R2 SP1, 2012 R2 (legacy MSI) | Untested |
| Debian, Ubuntu, Proxmox VE 7/8/9 (64-bit) | Tested (lab) |
| AlmaLinux, Rocky Linux (64-bit) | Untested |
| Linux agent without root (user mode, 0.76): files, Microsoft 365 and copy jobs only | Untested (CI) |
| macOS 13+, Apple silicon and Intel: files and folders | **Beta** (CI on macOS, contributor Macs) |
| macOS: PostgreSQL and MySQL jobs | Untested |
| macOS: Apple Developer ID signed packages | Untested (unsigned builds lose Full Disk Access on each update) |
| macOS: system / bare-metal, disk images, hypervisor hosts, VMware proxy, NAS share jobs | Not supported |

## Sources

| Source | Status |
|---|---|
| Files and folders on Windows and Linux | Tested |
| Disk images, bare-metal recovery (Windows, Linux) | Tested (recovery media in the checklist; Linux system restores onto GPT/UEFI, MBR/BIOS, LVM and whole disks as root in CI) |
| Hyper-V (2016+, Windows 10/11) | Tested (lab) |
| Hyper-V failover clusters | Untested |
| Hyper-V shared VHDX, VHD Set, pass-through disks | Not supported |
| VMware ESXi 6.7, 7, 8 and vCenter 7, 8 | Tested (lab: ESXi) |
| VMware raw device mappings, independent disks, several datacenters per vCenter | Not supported |
| Proxmox VE 7/8/9 virtual machines | Tested (lab) |
| XCP-ng | Not supported |
| SQL Server, PostgreSQL, MySQL/MariaDB (Windows, Linux) | Tested |
| Microsoft 365 (app registration, application permissions) | Tested |

## Storage targets

| Target | Status |
|---|---|
| Local folder, SMB, SFTP | Tested |
| S3-compatible (also Object Lock), Azure Blob | Tested (automated tests against emulators) |
| The *hardened repository* (append-only service) | Tested (immutability of stored files checked as root in CI) |

## How this list changes

A row moves from *Untested* to *Tested* only when the release checklist covers it. Anything that changes a row is written in the release notes. The lists of unsupported items match the *Project status and limits* section of the README and [KNOWN_ISSUES.md](../KNOWN_ISSUES.md).
