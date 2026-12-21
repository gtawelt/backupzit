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
| Malicious storage provider or man in the middle on storage | Sees encrypted, deduplicated blobs; can delete or alter them | Client-side encryption and authentication (altered data fails verification; since this release every sealed object also binds its type and name as AES-GCM associated data, format 2, so a valid ciphertext moved to another name or type fails too); *Check* and restore tests find loss; repair from a copy repository. Uploads also carry a transport checksum: Content-MD5 on every S3 PUT (since 0.54.2) and on every Azure Put Blob (this release), so a corrupted transfer is refused by the storage and retried. That is a transport check only, not a security hash and no substitute for the authenticated pack encryption |
| Attacker who controls the update source | Offers a malicious update | Signature required; release key offline; emergency and backup keys (see [RELEASING.md](../RELEASING.md)); the update path refuses unsigned or unknown-key releases |
| Ransomware on a source machine | Encrypted files get backed up | Anomaly detection pauses retention, copy jobs and replication after a suspicious backup; immutable storage |


## Repository format 2 (this release)

Encrypted repository objects have always been AES-256-GCM with a random nonce. Through format 1 the associated data was empty: a valid ciphertext moved to another name or type still decrypted, and only the content hash or the structure caught the move. Format 2 binds every sealed object to its type and name as associated data:

- **Blobs** bind `blob:<blob type>` (data, tree, map) and their ID. A blob cannot be passed off as a blob of another type or under another ID.
- **Pack headers** bind their type and the hash of the pack's content before the header. Format 2 names an encrypted pack by that hash (format 1 named it by the hash of the whole file); a header cannot be moved to another pack body.
- **Index files, snapshots and recover notes** bind their type and the hash of their plain text, which is also their file name in format 2 (format 1 named them by the hash of the sealed bytes). A file under another name, or a file from another folder, fails authentication.
- **Damaged-index copies** bind their type and their name below `index-damaged/`.
- **Key files** follow their own rule: the fixed type `key` and no name. The key file is read before the master key exists, so a name would be circular. New key files use format 2; old ones stay readable.

A format 2 object starts with its own envelope magic; an object without it is format 1 and is read with no associated data. Only the magic decides which format is read: a failed format 2 authentication is never retried as format 1. Format 1 repositories stay readable without a migration and new objects are written as format 2, also on top of old backups (a new backup in an old repository). Repositories created by this release say `version: 2` in their config; opening accepts 1 and 2. Unencrypted repositories store plain text; there is no associated data to bind.

Limit: format 1 objects remain readable and so do not get the binding until they are rewritten; a storage attacker can still delete or withhold objects (found by *Check* and restore tests and repaired from a copy; not prevented) or serve an older valid version of an object.
## Out of scope

- A malicious or compromised administrator of the console.
- Physical access to a running console server.
- Denial of service against the console from inside the trusted network.
- Side channels in the cryptography libraries used.

## Review

Re-read this file whenever a release adds a new way into the console (a new login method, a new API area, a new agent capability) and record the review in the release notes.