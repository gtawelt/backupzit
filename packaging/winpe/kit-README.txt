BackupZit Windows recovery kit
==============================

This kit builds the BackupZit Windows recovery ISO: a bootable Windows PE
medium with the BackupZit recovery program, for bare-metal restores of
disk images of Windows machines (USB stick or virtual machine).

Windows PE may not be redistributed, so BackupZit cannot publish a ready
Windows recovery ISO. The kit builds it on this PC from Microsoft's free
Windows ADK and its Windows PE add-on, which it installs from Microsoft
when they are missing (about 4 GB, under Microsoft's license terms:
https://learn.microsoft.com/windows-hardware/get-started/adk-install).

1. Unpack the kit into a folder on a Windows 10/11 or Windows Server PC
   (64-bit).
2. Optional, put into this folder:
   - recovery.json from the console (Recovery media -> Create recovery
     code -> Download recovery.json): the recovery environment then
     connects to the console without typing.
   - An access package (*.bzaccess, same page): restores without the
     console, with only its passphrase.
   - Drivers in the "drivers" folder (folders with .inf files), e.g. the
     VirtIO drivers for Proxmox/KVM VMs or a RAID controller driver.
3. Double-click "Build recovery ISO.cmd" and confirm the administrator
   prompt. The first build installs the ADK if needed; a build takes a few
   minutes.
4. backupzit-recovery.iso is written into this folder. Write it to a USB
   stick with Rufus or balenaEtcher, or attach it to a virtual machine.

Language, keyboard and time zone of the medium are those of this PC. For
other options (another language, the drivers of this PC, writing a USB
stick directly) run in an administrator PowerShell, e.g.:

    .\make-recovery-iso.ps1 -Language de-de -IncludeHostDrivers
    .\make-recovery-iso.ps1 -UsbDrive F: -Force

All options are described at the top of build-winpe.ps1 and in the
console's documentation (Restore -> Recovery ISOs).

BackupZit is free software under the GNU Affero General Public License v3
(LICENSE.txt); the licenses of the libraries in it are listed in
THIRD_PARTY_LICENSES.txt. Source code: https://github.com/gtawelt/backupzit
