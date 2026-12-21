# Threat model of the console

What the console protects, from whom, and what it does not promise. Practical hardening steps are in [SECURITY.md](../SECURITY.md) and the *Security & best practices* page of the guide.

## Assets

1. **Backup data** and the keys that open it (storage recovery keys, console backup key).
2. **Control of the agents**: the console can start backups, restores and job commands as root/SYSTEM on every agent.
3. **Credentials the console stores**: storage logins, hypervisor and Microsoft 365 secrets, LDAP binds, notification tokens (encrypted with `secrets.key`).
4. **The audit log**, a hash-chained record of what happened.
5. **The update path**: what consoles and agents install.

## Trust boundaries

| Boundary | Rule |
|---|---|
| Browser ↔ console | TLS; sessions; every POST must come from the console's own origin (CSRF); two-factor sign-in; sensitive actions ask for password or second factor again |
| REST API ↔ console | Scoped API tokens, same permission checks as the web console |
| Agent ↔ console | Enrollment code (single use, expires), then a pinned connection; the console never connects out to an agent |
| Agent ↔ storage | Agents hold the storage credentials of their targets, never the console's other secrets |
| Console ↔ database | Local PostgreSQL; the console refuses a database migrated by a newer version |
| Release ↔ installer | Ed25519 signature checked by console and agents against keys built into the program |

## Attackers and what they can do

| Attacker | Gets | Stopped by |
|---|---|---|
| Someone on the network, no account | Login page only | TLS, login throttling and blocking, no unauthenticated API beyond enrollment and health |
| Stolen password of an operator | Operator rights | Two-factor, role limits, four-eyes approval for destructive actions, audit log |
| Compromised administrator | Everything the console can do, including restores and job commands on agents | **Not stopped.** Limit the number of admins, four-eyes approval, alerting on the audit log, immutable storage so data cannot be deleted |
| Compromised console server (root) | Control of all agents, `secrets.key`, stored credentials | **Not stopped.** Agents keep verifying signed updates, but jobs run what the console says. Keep the console on its own machine, patched; immutable storage and offline copies protect the data |
| Compromised agent machine | That machine's data, its storage target's credentials and key | Separate targets and keys for machines that must not trust each other; immutable storage; it cannot read console secrets or other agents' enrollment |
| Malicious storage provider or man in the middle on storage | Sees encrypted, deduplicated blobs; can delete or alter them | Client-side encryption and authentication (altered data fails verification); *Check* and restore tests find loss; repair from a copy repository. Uploads also carry a transport checksum: Content-MD5 on every S3 PUT (since 0.54.2) and on every Azure Put Blob (this release), so a corrupted transfer is refused by the storage and retried. That is a transport check only, not a security hash and no substitute for the authenticated pack encryption |
| Attacker who controls the update source | Offers a malicious update | Signature required; release key offline; emergency and backup keys (see [RELEASING.md](../RELEASING.md)); the update path refuses unsigned or unknown-key releases |
| Ransomware on a source machine | Encrypted files get backed up | Anomaly detection pauses retention, copy jobs and replication after a suspicious backup; immutable storage |

## Out of scope

- A malicious or compromised administrator of the console.
- Physical access to a running console server.
- Denial of service against the console from inside the trusted network.
- Side channels in the cryptography libraries used.

## Review

Re-read this file whenever a release adds a new way into the console (a new login method, a new API area, a new agent capability) and record the review in the release notes.
