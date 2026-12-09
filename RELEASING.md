# Releasing BackupZit

## Version scheme

This fork is not the official BackupZit line, so its versions must never equal an upstream version. A release is `<upstream base>-gtawelt.N`, for example `0.72.0-gtawelt.1`; the tag is `v0.72.0-gtawelt.1` and the release title is "BackupZit 0.72.0-gtawelt.1". The base must be above the last released base, because the updater orders by base version first and by N only between releases of the same base.

## Channels

| Channel | Update source | Who should use it |
|---|---|---|
| **stable** (default) | `https://github.com/gtawelt/backupzit/releases/latest/download`; Docker tags `latest` and `<version>` | everyone |
| **testing** | `https://github.com/gtawelt/backupzit/releases/download/testing`; Docker tag `testing` | test consoles only; a candidate can be replaced by a corrected one |

## Steps of a release

1. **Develop on `develop`.** CI (`ci.yml`) must be green: vet, tests, race detector, fuzzing, gosec, staticcheck, govulncheck.
2. **Tag** `vX.Y.Z` on that commit and push it. GitHub builds the packages (workflows `release-packages.yml`: Windows MSI, Windows recovery kit, Linux .deb/.rpm, prebuilt signing tools; `macos-pkg.yml`: macOS package). The release gate (`release-gate.yml`) refuses a commit on `main` or a tag without a green CI run of that exact commit. The Linux recovery ISO (`packaging/linux-recovery/build-iso.sh`) is still built by hand. No Windows recovery ISO is published: Windows PE may not be redistributed (Windows ADK license), so the release carries the Windows recovery kit (`backupzit-recovery-kit-windows.zip`, `packaging/winpe/build-kit.ps1`), which builds the ISO on the user's PC from Microsoft's ADK; the workflow builds a test ISO from the kit and throws it away.
3. **Publish a candidate** on the machine that holds the release key, in a checkout of the tag (no Go, .NET or WiX needed, Git Bash on Windows works): `CANDIDATE=1 ./packaging/fetch-and-publish.sh X.Y.Z /path/to/release.key [notes.md]` (pre-release, also copied to the testing channel). It waits for the builds, checks their SHA-256 sums, signs the list of agent installers, builds the server package, signs the manifest and publishes. Without a notes file, GitHub generates the notes from the merged pull requests. The release key never goes to GitHub: only this step signs.
   Building everything by hand (on a machine with Go, WiX and a Mac package from `packaging/macos/fetch-pkg.sh`) still works: `packaging/windows/build-msi.ps1`, `KEY=... packaging/linux/build-packages.sh X.Y.Z`, then `packaging/publish-release.sh`.
   The fork currently publishes packages, recovery media and the Windows recovery kit without appliance images; name that omission in the release notes instead of advertising missing assets.
4. **Test the candidate** in the lab (see the checklist below) on the testing channel.
5. **Soak time before promotion.** From 1.0: a minor release stays on *testing* for at least **7 days** with no open `blocker` issue; a patch release for at least **48 hours**, or less only for an actively exploited security problem (then say so in the notes).
6. **Promote:** `./packaging/promote-release.sh X.Y.Z` (refuses without the Linux recovery ISO or the Windows recovery kit), then `git merge --ff-only vX.Y.Z` into `main`.
7. A faulty release is never edited: publish the next patch. A promoted release that lost or damaged data gets a warning in the release notes (`packaging/release-notes.sh`) at once.

### Lab checklist for a candidate

- [ ] Update an existing console from the previous stable release, agents update afterwards.
- [ ] Update from the oldest release still supported, on a copy of a real database.
- [ ] Failed update (stop the new service): the console comes back with the old program and database.
- [ ] Backup and restore of every source in the README's support table that this release touched, to one local and one network storage; hash comparison.
- [ ] Restore with the recovery media and the recovery sheet, without the console.
- [ ] Repositories of the previous release (compat fixtures) open, check and restore.
- [ ] `tools/perfcheck/perfcheck.sh` passes (no core benchmark more than 3x slower).
- [ ] Release notes mention every change of behavior, every migration and every new minimum agent version.

## Release signing keys

The console and agents trust the public keys in `internal/update/update.go` (`TrustedKeys`). A release is valid if **any** of them signed it.

| Key | Use | Where it lives |
|---|---|---|
| `release.key` | signs every release | offline, the only key that is used |
| emergency key | signs a release only when `release.key` is lost or compromised | offline, never on the build machine |
| backup release key | second fallback | offline, separate place from the other two |

Rules:

- The private keys are never in the repository, in CI or on a machine that is online while signing is not happening. Keep at least **two encrypted copies** of each, in different places.
- **Lost key:** sign the next release with the emergency key; it already is trusted by every installed console and agent. Add a new release key in the same release and keep the remaining keys.
- **Compromised key:** sign a release with a different key that removes the compromised key from `TrustedKeys` and publish it at once, with a notice. Consoles and agents that have not updated yet still trust the old key, so also tell users to install this release by hand, from a source they verified.
- **Rotation** (yearly, or after a person with access left): generate a key with `go run ./tools/release keygen -out DIR`, add its public half to `TrustedKeys`, release, and after one minor release remove the old public key.
- Before 1.0 the emergency key path must be tried once end to end on a test console (release signed only by the emergency key is accepted and installed).
