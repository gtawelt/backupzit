# Architektur

Dieses Dokument beschreibt die Schichten von Backupzit und die Regeln, wer wen
importieren darf. Die Regeln werden von `internal/archtest` bei jedem
`go test ./...` geprüft (also auch in der CI). Ein Verstoß lässt den Test
scheitern.

## Die vier Bereiche

| Bereich | Wo heute | Aufgabe |
|---|---|---|
| **CLI** | `cmd/backupzit-agent`, `cmd/backupzit-repo` | Befehle für Admins und Skripte; arbeitet lokal auf Repository und Agent |
| **GUI** | Web-Konsole in `internal/server` (`templates/`, `static/`, `i18n/`, `web_*.go`), `cmd/backupzit-tray`, GUI von `cmd/backupzit-recovery` | Bedienoberflächen, ohne eigene Backup-Logik |
| **API** | `internal/api` (Protokoll Agent ↔ Server), REST `/api/v1` in `internal/server/restapi` (`openapi.json` im Server-Paket) | Die definierte Schnittstelle, über die Dienste und Oberflächen sprechen |
| **Recovery** | `internal/recovery`, `cmd/backupzit-recovery` (Windows/WinPE), `internal/linuxrecovery`, `cmd/backupzit-recovery-linux` (Linux-System-Restore) | Wiederherstellung von nacktem Blech aus WinPE/Live-Medium; beide Frontends nutzen den gemeinsamen Storage-/Repository-Core, aber weder Konsole noch API |

## Schichten (von unten nach oben)

Ein Paket darf nur Pakete der eigenen oder einer tieferen Schicht importieren.

| # | Schicht | Pakete |
|---|---|---|
| 0 | Grundlagen (kennen keine Backups) | `units`, `schedule`, `cloudflare`, `syslogsend`, `totp`, `samlcheck`, `webauthn` (Sicherheitsschlüssel und Passkeys als zweiter Faktor; `webauthn/webauthntest` ist der Schlüssel der Tests), `markdown`, `stagedir` (räumt Arbeitsordner abgebrochener Datenbank-Backups auf), `fsutil`, `tlsutil`, `logfile`, `leftover`, `localipc`, `netcfg`, `agentcap`, `hypinv`, `nbd`, `vmlock`, `vss`, `winenc`, `macperm`, `launchd`, `hardened`, `trayhide`, `uilang`, `uicheck`, `imaging/ntfsresize`, `apierr` (stabile REST-Fehlercodes), `design` (gemeinsame Farben aller Oberflächen, erzeugt aus `tokens.json`); dazu die reinen, UI- und speicherfreien Regeln `domain/runstate`, `domain/agentstate`, `domain/rpo`, `domain/readiness`, `domain/authz` |
| 1 | Speicher | `accesspkg` (verschlüsseltes Zugangspaket), `backend` (Objektspeicher), `repo` (Repository-Format), `storagecfg` (Abbildung gespeicherter Zugangsdaten auf Backend-Optionen) |
| 2 | Engine | `archiver`, `restorer`, `imaging`, `diskimg`, `checker`, `runinfo`, `apfssnap`, `instantnfs`, `vmspec` (neutrale VM-Beschreibung, nutzt `repo`) |
| 3 | Workloads | `hyperv`, `vmware`, `vmfs`, `pve`, `m365`, `mssql`, `mysqldb`, `pgsql`, `sysbackup`, `linuxrecovery`, `recovery`, `update` |
| 4 | Protokoll | `api` (Drahtformat Agent ↔ Server), `jobopts` (gemeinsamer Job-Optionskern), `anomaly` |
| 5 | Dienste | `agent`, `server`, `server/scheduler` (reine Scheduler-Zeitlogik), `server/retention` (reine Retention-Politik: Form->`repo.RetentionPolicy`, Vergleiche; Plan-Kern bleibt in `repo`/`agent`), `server/auditchain` (reine Audit-Hash-/Kettenlogik; `AppendAudit` mit Lock/Head bleibt in `server`), `server/approvals` (reine Freigaben-Politik: `Policy`/`Expires`, Titel, `ChangeKey`, fail-closed-Lesen der fourEyes-Einstellung; Aufzeichnen/Entscheiden/Ausführen bleibt in `server`), `server/report` (reine Berichts-Periodenlogik: `ResolvePeriod`, Presets, `WeekStart`; Datenzugriff, PDF und Mail bleiben in `server`), `server/core` (Dienst-Kern: REST-DTOs, gemeinsame Fehler/Perms und reine Helfer; einziger Import der Handler, Vertrag `Store`/`Backend` — die Implementierung ist der bestehende Server-`Store` hinter einem Adapter, weil seine Typen und Methoden in 77 Server-Dateien leben), `server/restapi` (REST-Handler nur über `server/core`; das `s.api(Perm...)`-Gate bleibt im Server-Paket), `server/web` (Web-Handler der Netzwerk-, VMware- und Update-Seiten nur über `server/core` und Deps-Callbacks; Templates/Static/i18n-Embeds und das Rendern bleiben im Server-Paket), `server/runs` (Schreiben von Run-Zeilen: Spaltenmodell, Defaults, Insert und Einmaligkeitsprüfung; keine HTTP- oder Konfigurationslogik), `server/targets` (Storage-Zielmodell mit reinen Eigenschaften wie lokal, unveränderlich, Uploadanzahl; Datenbank und Formulare bleiben in `server`) |
| 6 | Frontends | `cmd/*` |

Zusätzliche Regeln:

- `agent` und `server` kennen sich nie; sie sprechen nur über `internal/api`.
- Die Konsole hängt nicht von `recovery` ab. Das gemeinsam verwendete Zugangspaket-Format liegt in `accesspkg`.
- `recovery` und `cmd/backupzit-recovery` importieren keine Dienste, kein
  `api` und keine Workload-Konnektoren (WinPE-Image bleibt klein, Wiederherstellung
  hängt nicht von Server oder Hypervisor-Code ab).
- `linuxrecovery` und `cmd/backupzit-recovery-linux` sind der eigenständige
  Linux-System-Restore: Sie dürfen `sysbackup` verwenden, aber weder `server`,
  `agent`, `api` noch `localipc` importieren.
- `cmd/backupzit-server` kennt `agent` nicht, `cmd/backupzit-agent` kennt `server`
  nicht, `cmd/backupzit-tray` spricht nur über `localipc`/`api` mit dem Agent und
  nie direkt mit Repository oder Backend.
- Neue Pakete müssen in `internal/archtest/archtest_test.go` (`layerOf`) einer
  Schicht zugeordnet werden.
- Testhelfer (`testutil`, `testutil/roottest`) und `e2e` stehen außerhalb der
  Schichten (`-1`). `testutil/roottest` importiert nichts aus dem Modul, damit
  ihn auch die Tests von `hardened` nutzen können (`testutil` importiert
  `hardened`); er lässt Tests, die root brauchen, im CI-Job mit
  `BACKUPZIT_ROOT_TESTS=1` scheitern statt sie zu überspringen.
- Handler-Unterpakete importieren nur den Dienst-Kern: `internal/server/restapi`
  und `internal/server/web` dürfen `internal/server` (ausser
  `internal/server/core`), `internal/repo`, `internal/backend` und
  `internal/agent` nicht importieren (D-11, nur Imports, keine
  Quelltext-Prüfung); `internal/server/core` importiert weder `server`
  noch `repo`/`backend`/`agent`.
- `cmd/*` ist nur Wiring (Ratsche `cmdAllowed` im Archtest): Ein `cmd`-Paket darf
  nur die dort gelisteten internen Pakete importieren. Startwert ist die
  gemessene Ist-Importmenge je `cmd`-Paket; ein neuer Import außerhalb der
  Liste lässt `TestLayering` scheitern (hart), eine nicht mehr genutzte
  Listenzeile muss die Extraktion entfernen, die sie überflüssig macht.
- Dateigrößen sind nur Bericht: `TestFileSizeReport` loggt die größten
  Nicht-Test-Dateien (`go test -v ./internal/archtest`) und schlägt nie fehl —
  kein harter Deckel, der bei jedem Upstream-Abgleich bräche.

## Zielbild und Fahrplan

Heute ist die Schichtung unterhalb der Dienste bereits sauber und zyklenfrei.
Die Unschärfe sitzt in zwei Stellen:

1. `internal/server` (~58k Zeilen) mischt HTTP-Handler der Web-Konsole, die REST-API,
   die Geschäftslogik (Scheduler, Aufbewahrung, Freigaben, Statistik) und die Datenbank.
2. `cmd/backupzit-agent` enthält CLI-Befehle mit eigener Ablauflogik
   (z. B. Wiederherstellung, Prune), die nicht aus anderen Frontends nutzbar ist.

Ziel: Web-Konsole, REST-API und CLI nutzen dieselben Dienstfunktionen.
Web-Konsole und REST-API sind zwei gleichberechtigte Adapter über demselben
Dienst-Kern: Die Web-Seiten gehen nicht über die REST-API, und keine von
beiden enthält eigene Regeln. Was eine neue Leseschnittstelle liefert, kommt
aus derselben Funktion wie die Web-Seite und verlangt dasselbe Recht
(`TestAPIReadsLikeThePages`). Bewusst nicht in der REST-API: Zugangsdaten,
Wiederherstellungsschlüssel, Benutzer, Einstellungen, das Löschen von Backups
und das Entscheiden über Freigaben. In kleinen, verhaltensneutralen
Schritten:

1. Dieses Dokument und die Abhängigkeitsprüfung (erledigt in diesem Schritt).
2. Logik ohne HTTP-Bezug aus `internal/server` in eigene Pakete unter der
   Dienste-Schicht herausziehen (Kandidaten: Scheduler/Kalender, Retention-Planung,
   Auditkette, Freigaben, Berichte), jeweils mit eigenen Tests.
   Stand: Scheduler-Zeitlogik erledigt (`internal/server/scheduler`, reine
   Funktionen zuerst, dünne Wrapper in `server`, Tick bleibt dort);
   Retention-Politik und Auditkette erledigt (`internal/server/retention`
   bzw. `internal/server/auditchain`, migrierte Tests, Wrapper/Aliase in
   `server`; Plan-Kern in `repo`/`agent` und `AppendAudit` unverändert);
   Freigaben-Politik und Berichts-Periodenlogik erledigt
   (`internal/server/approvals` bzw. `internal/server/report`, migrierte
   Tests mit gepinnten Erwartungen, Wrapper/Aliase in `server`;
   Entscheidungsschritte, `ListRunsBetween`/`BuildReport` und die
   PDF-Erzeugung unverändert im Kern) — alle isolierten Pakete aus
   diesem Schritt sind damit erledigt; die Web/REST-Trennung folgt
   in Schritt 3. Die `cmdAllowed`-Ratsche (Schritt 4) und der
   Größenbericht bleiben als Regeln bestehen; gemessen schrumpft
   die Ratsche erst, wenn auch die Rest-Befehle aus `cmd` wandern
   (Stand nach Schritt 4 unten).
3. Web-Konsole und REST-API in Unterpakete trennen, die nur noch den Dienst-Kern
   aufrufen; Web-Handler dürfen keine Store-/Repo-Logik enthalten.
   Stand: Dienst-Kern (`internal/server/core`), REST-API
   (`internal/server/restapi`, nur über den Kern, Gates unverändert)
   und die Web-Handler der Netzwerk-, VMware- und Update-Seiten
   (`internal/server/web`, nur über den Kern bzw. Deps-Callbacks,
   dünne Wrapper in `server`) erledigt; der Server-`Store` selbst
   bleibt mit seinen Methoden im Server-Paket und wird vom Kern per
   Adapter genutzt (D-04: ein Typ-Umzug aller 77 Methoden-Dateien
   wäre der Big-Bang). Die übrigen Web-Seiten (Seiten-Rendering aus
   `server.go` und den Folgedateien, Datei-Browse mit direktem
   Repo-Zugriff) bleiben vorerst im Server-Paket (D-04-Offenpunkte
   in der Inventur); die Agent-API bleibt ebenfalls vorerst im
   Server-Paket (D-04-Offenpunkt in der Inventur).
4. CLI-Befehle: Ablauflogik aus `cmd/backupzit-agent` in `internal/agent` bzw. die
   Engine verschieben, `cmd` bleibt Argumente-Parsing und Ausgabe.
   Stand (05-09/05-10 erledigt): Prune/Recover (`internal/agent`
   als PruneFlow/RecoverFlow) und Image-Restore/Recovery
   (ImageRestoreFlow, ImageIndex/OpenImageVolume, RecoveryFlow)
   liegen in `internal/agent`; das Cmd parst, promptet und druckt
   nur noch. Die gemessene `cmd/backupzit-agent`-Importmenge bleibt
   27 Pakete, weil die Rest-Befehle (u. a. boot-repair, disk-clone,
   image-backup, image-layout, partition-restore, prepare-hardware
   sowie die generischen Befehle wie backup/check/restore/
   system-restore) die Pakete weiter nutzen — diese Reste sind
   D-04-Offenpunkte für eine Folgephase (Inventur O-2/O-4). Die
   Ratsche schrumpft erst mit ihnen; kein Eintrag wächst.
5. Recovery: gemeinsame Wiederherstellungslogik von CLI (`recovery`-Befehl) und
   GUI liegt ausschließlich in `internal/recovery`.
   Stand (05-11 geprüft, bestätigender Abschluss ohne Umbau): Die
   Image-Wiederherstellung läuft ausschließlich über `internal/recovery`
   (`Source`/`Open`/`Job.Check`/`Run`/`RunClone`, Sentinel-Fehler
   unverändert) — der Agent-Aufrufer ist `ImageRestoreFlow`, die
   GUI nutzt dieselbe API über `cmd/backupzit-recovery` (Phase 2,
   tabu). Ein zwischen Agent-Flows und `internal/recovery`
   duplizierter Ablauf ist nicht belegt: `restore` ist der
   Datei-Restore über die Engine (`restorer`), `system-restore`
   der Linux-System-Restore über `sysbackup` (beide keine
   Image-Logik; `internal/recovery` importiert `sysbackup` per
   Archtest ausdrücklich nicht), und clone/partition-restore sind
   Aufrufer von `recovery.Run`/`RunClone` mit Ablauf im Cmd.
   Diese drei Zeilen sind D-04-Offenpunkte (Folgephase, Inventur
   O-4); ein Umbau nach `internal/recovery` wäre verhaltens- und
   schichtenwidrig, also unterblieben (D-04).

Jeder Schritt ändert weder Repository-Format noch Verhalten und bringt seine
Tests grün durch.

## Umsetzungsstand der Architektur-Konsolidierung

Die begonnenen Schritte wurden verhaltensneutral fortgesetzt:

- Reine Regeln liegen in `internal/domain`: Run-Werte,
  Agent-Präsenz, RPO, Berechtigungen/Rollen sowie Konto- und Login-Schutzregeln.
- `internal/jobopts` besitzt den vollständigen Job-Optionskern mit Validierung,
  Defaults, Laufzeitübertragung an Agenten und Backup-Fensterregeln; Formulare
  und Freigaben bleiben in der Konsole.
- `internal/storagecfg` bündelt gespeicherte Zugangsdaten, Zielvalidierung,
  lokale Zielarten und Uploadregeln; `internal/accesspkg` besitzt das
  `.bzaccess`-Format unabhängig von der Recovery-Ausführung.
- `internal/recovery` enthält die gemeinsame Image-Planung (`AutoLayoutOptions`,
  `SuggestImageLayout`, `PreferredLayoutMode`, `LayoutNeeded`). Der WinPE-Wizard
  und der Agent-Flow verwenden sie.
- `internal/recovery` schreibt außerdem ein hash-verkettetes JSONL-Journal für
  Offline-Restores und Clones; WinPE und der Linux-Einstieg nutzen dieselbe
  Append-/Verify-Funktion, ohne Konsole oder Datenbank. Bei verschlüsselten
  Repositories wird die Kette zusätzlich mit einem aus dem Repositorieschlüssel
  abgeleiteten HMAC authentifiziert; unkeyed-Journale bleiben als Altformat
  lesbar, werden aber nicht still als authentifiziert akzeptiert. Optional
  signiert `backupzit-recovery-journal` die gesamte Journaldatei mit Ed25519;
  die Prüfung pinnt den öffentlichen Schlüssel außerhalb der Journaldatei.
- Der Linux-Recovery-Einstieg ist eigenständig:
  `internal/linuxrecovery` prüft Snapshots und Ziele, `cmd/backupzit-recovery-linux`
  öffnet Zugangspakete und Repositories direkt und ruft `sysbackup.Restore` ohne
  Konsole, Agent oder Datenbank auf. `cmd/backupzit-recovery` bleibt der
  Windows/WinPE-Pfad; die getrennten Frontends halten `sysbackup` aus dem
  WinPE-Binary heraus.
- `internal/server/runs` besitzt Run-Inserts und die zentralen Statusübergänge
  (Abschluss, Abbruch, Probe-Claim, Timeout, Korrekturen). `internal/server/targets`
  besitzt das Target-Modell mit reinen Eigenschaften. `internal/apierr` liefert
  stabile REST-Fehlercodes und auf Wunsch des Aufrufers (`Accept`) die Form
  nach RFC 9457; OpenAPI-Schema-Prüfungen laufen gegen echte GET-Antworten.
  In den Tests steht `checkAPIContract` vor der Konsole: Ein Status oder
  Fehlerkörper, den `openapi.json` nicht nennt, lässt den Test scheitern.
  Listen blättern über einen Cursor aus Zeit und ID; die nächste Seite steht
  im `Link`-Header, der Körper bleibt eine einfache Liste.

Offen für die nächsten Scheiben bleiben: die weitere Zerlegung von Identitäts-,
Flotten- und Storage-Datenzugriff aus `internal/server`, optional signierte Zugangspakete
und der komplette ISO-Start ohne Konsole in
einer Einweg-VM. Die bestehende Konsolen-API und die Datenbankschemata wurden
durch diese Schritte nicht geändert.

## Repository-Format 2 (Associated Data)

`internal/repo`: jedes versiegelte Objekt bindet Typ und Name als AES-GCM-Associated-Data.
Ein Objekt der Formatversion 2 beginnt mit der Hülle `BZOBJ2\n` + Nonce + Chiffrat+Tag; fehlt sie,
ist es Format 1 (Nonce+Chiffrat, AAD nil) und bleibt lesbar. Die Hülle entscheidet das Format,
nie ein erneuter Versuch nach fehlgeschlagener Authentifizierung. AAD = `backupzit object v2\n` + kind + `\n` + name.

| Objekt | kind | name |
|---|---|---|
| Blob | `blob:<BlobType>` | Blob-ID (= Hash des Klartexts) |
| Pack-Header | `pack-header` | Hash des Pack-Inhalts vor dem Header (v2-Pack-ID) |
| Index, Snapshot, Recover-Note | `index`, `snapshot`, `recover-note` | Hash des Klartexts = Dateiname |
| Index-damaged-Kopie | `index-damaged` | Pfad-Suffix unter `index-damaged/` |
| Key-Datei | `key` | leer (fester Typ; kein Name, damit nichts zirkulär wird) |

Verschlüsselte Repositories schreiben neue Objekte als Format 2; die Config sagt `version: 2` (neu angelegt),
`Open` akzeptiert 1 und 2. v1-Repositories und v1-Objekte (auch die Kompat-Fixtures) bleiben ohne Migration lesbar.
Unverschlüsselte Repositories speichern Klartext und unverändert (keine Hülle, Namen unverändert).
Siehe `docs/THREAT_MODEL.md` (Abschnitt „Repository format 2“) und die Release-Notes.
