# Known issues and limits

Open bugs are GitHub issues. These labels are used:

- **blocker**: stops the next release (data loss, restore that fails, failed update that does not roll back, security problem).
- **1.0**: must be done or decided before the 1.0 release.
- **known-issue**: understood, not fixed yet; this file links to it.

The *Project status and limits* section of the README lists what is not supported. As of 1.0 planning (December 2026):

| Area | Limit | Tracking |
|---|---|---|
| Storage | No redundancy inside the repository: a damaged pack is found by *Check*, not repaired. Repair from a copy repository is planned; until then keep a **copy job** to a second target. | label `1.0` |
| Restore tests | Verification checks stored data; an automatic test restore job is planned. | label `1.0` |
| Hyper-V | Shared VHDX, VHD Set and pass-through disks | README |
| VMware | Raw device mappings, independent disks, several datacenters per vCenter | README |
| XCP-ng | Not supported | README |
| macOS | NAS share jobs; PostgreSQL and MySQL jobs not validated; Developer ID packages not field-tested | README |
