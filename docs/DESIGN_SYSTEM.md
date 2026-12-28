# BackupZit Designsystem

Dieses Dokument beschreibt die gemeinsamen Regeln aller Oberflächen: der
Web-Konsole, des Tray-Fensters, des Windows-Recovery-Programms und des
PDF-Berichts. Farben, Schatten und Größen kommen aus einer Quelle,
`internal/design/tokens.json`. Die Regeln der Konsole stehen in
`internal/server/static/style.css`; die Templates bleiben servergerendert.

## Eine Quelle für alle Oberflächen

`tokens.json` folgt dem Format der Design Tokens Community Group (2025.10).
Bei einer Farbe wird `hex` geändert; die Komponenten daneben rechnet das
Werkzeug nach. Danach:

```
go run ./tools/tokens
```

| Oberfläche | Erzeugt wird | Themen |
|---|---|---|
| Konsole | Block `tokens:begin … tokens:end` in `style.css` | hell, dunkel |
| Tray-Fenster | derselbe Block in `cmd/backupzit-tray/ui.html`, nur verwendete Tokens | hell, dunkel (nach System) |
| Windows-Recovery | `internal/design/tokens_gen.go`, benutzt in `theme_windows.go` | hell |
| PDF-Bericht | `internal/design/tokens_gen.go`, benutzt in `reportpdf.go` | hell |

Das Erzeugte wird eingecheckt und nie von Hand geändert.
`TestGeneratedFilesAreCurrent` schlägt an, wenn der Lauf vergessen wurde.

## Farben und Themen

`--bz-*` sind die kanonischen Tokens. Die kurzen Namen wie `--bg`, `--panel`
und `--ok` sind dauerhafte Aliase darauf; die meisten Regeln verwenden sie.
Neue Regeln verwenden einen der beiden Namen, keine hexadezimalen Farben.

| Zweck | Tokens |
|---|---|
| Flächen | `--bz-bg`, `--bz-panel`, `--bz-panel-2` |
| Text | `--bz-text`, `--bz-muted` |
| Zierlinien (ohne Kontrastvorgabe) | `--bz-line`, `--bz-line-2` |
| Rahmen von Feldern, Schaltflächen und Kacheln | `--bz-edge` |
| Akzent und Fokus | `--bz-accent`, `--bz-accent-hover`, `--bz-accent-soft`, `--bz-accent-text` |
| Navigation | `--bz-side`, `--bz-side-text`, `--bz-side-muted`, `--bz-side-hover`, `--bz-side-on`, `--bz-side-focus` |
| Status | `--bz-ok`, `--bz-warn`, `--bz-bad`, `--bz-info` mit jeweiligem `*-bg` |
| Rollen | `--bz-role-admin-fg`, `--bz-role-admin-bg` |

Light ist das Fundament in `:root`. Dark überschreibt nur die `--bz-*`-Werte,
einmal für die Systemeinstellung und einmal für die gespeicherte Auswahl.
Beide Blöcke erzeugt das Werkzeug aus denselben Werten.

Text erreicht mindestens 4.5:1; Rahmen von Bedienelementen und der Fokus
mindestens 3:1. `TestContrast` in `internal/design` prüft die verwendeten
Paare für beide Themen, auch Hover-Zustände. Ein neues Paar wird dort
eingetragen. Zustände werden nie nur durch Farbe
übermittelt: Badges tragen Text und einen Punkt, Hinweise behalten ihre
Überschrift. Die gedämpfte Textfarbe ist absichtlich dunkler beziehungsweise
heller als reines Grau, damit sie auch auf `--bz-bg` und der Sidebar lesbar
bleibt. Chartfarben sind dieselben Statusfarben wie im Rest der Oberfläche.

## Größen

Schriftgrößen und Abstände haben eine feste Skala: `--bz-fs-xs` bis
`--bz-fs-2xl` und `--bz-space-1` bis `--bz-space-8`. Neue Regeln verwenden
sie. Der Bestand an Sonderwerten bleibt vorerst, darf aber nur sinken:
`TestNoNewValuesOutsideTheTokens` zählt Schriftgrößen außerhalb der Skala und
feste Farben. Wer welche entfernt, senkt dort die Zahl.

Was man anklickt, ist mindestens `--bz-target` (24 px) hoch. Ausgenommen sind
Links im Fließtext und Links mit genug Abstand zum nächsten Ziel (WCAG 2.2,
2.5.8).

## Komponenten

Die vorhandenen Klassen sind der Baukasten. Eine Ansicht verwendet sie,
statt ähnliche Regeln lokal nachzubauen:

- **Aktionen:** primäres `button`/`.btn`; `button.secondary` bzw.
  `.btn.secondary-link`; `button.ghost`; `button.link`; `button.danger`.
  Zerstörende Aktionen tragen eine klare Beschriftung und bleiben zusätzlich
  serverseitig geschützt.
- **Flächen:** `.panel` für Arbeitsbereiche, `.stat` für Kennzahlen,
  `.callout`/`.flash` für Hinweise, `.empty` für leere Ergebnisse.
- **Status:** `badge` plus übersetzte Bezeichnung, erzeugt über das
  `status`-Template. `--ok`, `--warn`, `--bad`, `--info` tragen die
  semantische Bedeutung; neue Statusarten erfinden keine eigenen Farben.
- **Formulare:** Label, Hilfe unmittelbar am Feld, Pflicht- und Fehlermeldung
  nah am betroffenen Feld. Keine Fehlermeldung nur in einem globalen Balken,
  wenn das Feld eindeutig bestimmbar ist. Browser-Validierung und
  Servervalidierung bleiben getrennt; die Serverseite ist maßgeblich.
- **Tabellen:** liegen in `.table-wrap`, damit schmale Ansichten horizontal
  scrollen statt die Seite zu verbreitern. Kopfzellen benennen ihre Spalte.
  Zeilenaktionen bleiben als Row-Menü erreichbar und schließen mit Escape.
- **Navigation:** aktive Seiten tragen `class="on"` und
  `aria-current="page"`. Der mobile Menüknopf pflegt `aria-expanded`; Escape
  schließt das Menü und gibt den Fokus zurück. Der Skip-Link führt zu
  `#main`.

## Bewusste Muster und Nicht-Ziele

- Bestätigungen bleiben zunächst native Browserdialoge. Sie sind fokussicher
  und für assistive Technologien verlässlich. Ein eigenes Modal-System wird
  nicht eingeführt; falls später nötig, ist `<dialog>` mit Fokusverwaltung
  zu verwenden.
- Erfolgsmeldungen bleiben serverseitige Flash-Meldungen. Sie überleben den
  Redirect. Kleine asynchrone Aktionen nutzen sichtbaren Status und
  `#live` (`role="status"`). Eine Toast-Schicht wird nicht eingeführt.
- Seitenwechsel sind echte Navigationen. Skeletons sind kein Ersatz dafür.
  Ladezustände erscheinen nur bei asynchronen Teilaktionen, etwa dem Laden
  von Inventar oder der M365-Auswahl.
- **Live-Ansichten:** Solange etwas läuft (`data-autorefresh`), fragt `app.js`
  dieselbe Seite alle 5 Sekunden ab und gleicht nur die Bereiche mit
  `data-live="name"` an. Fokus, Scrollposition, geöffnete `details` und
  getippter Text bleiben. Zeilen, die wandern können, tragen `data-key`.
  Angesagt wird nur das Ende: Das fertige Element trägt den Satz in
  `data-live-say`. Jeder Bereich, in dem etwas laufen kann, bindet
  `{{template "livelink"}}` ein, den Link „Aktualisieren“ für Browser ohne
  JavaScript. `<meta refresh>` und Seiten, die sich selbst neu laden, gibt es
  nicht. Die Abfragen tragen den Header `X-BackupZit-Live` und verlängern die
  Sitzung nicht. Skripte, die Felder in einem solchen Bereich einrichten,
  melden sich mit `onContent` an, nicht mit `DOMContentLoaded`.
- Bekannte Hilfe steht sichtbar am Feld. `title` ist nur Zusatzinformation,
  nie der einzige Träger einer sicherheitsrelevanten Aussage.
- Komplexität wird mit `details`, einzeiligen Filterleisten und typabhängigen
  Feldern erst bei Bedarf gezeigt. Die Oberfläche wird nicht flächendeckend in
  Karten umgebaut.
- Bewegung ist sparsam. `prefers-reduced-motion` deaktiviert Puls,
  Übergänge und programmatisches Smooth-Scrolling.

## Texte und Übersetzungen

Jeder sichtbare Text stammt aus den Katalogen unter
`internal/server/i18n/` oder einer Template-Funktion. Dies gilt auch für
Texte, die `app.js` zur Laufzeit erzeugt: Das Layout gibt sie als
`data-msg-*`-Attribute aus, `app.js` liest sie über `msg()`. Ein englischer
Fallback im Skript ist unzulässig, weil er in anderen Sprachen still sichtbar
würde. Neue Schlüssel werden in allen gepflegten Katalogen ergänzt.

Zahlen, Zeiten und Datumsangaben werden serverseitig sprachabhängig
formatiert. Lange Übersetzungen müssen umbrechen und dürfen keinen
Seitenüberlauf erzeugen; Labels und Überschriften nutzen die vorhandenen
Umbruchregeln.

## Prüfung

`TestTemplateTextsAreTranslated`, `TestCatalogs` und
`TestJavaScriptTextsHaveTranslationKeys` halten Texte und Kataloge
beisammen. `TestContrast` prüft die Kontraste aller Oberflächen.
`TestConsoleHasKeyboardEntryAndMotionPreference` prüft Skip-Link,
Navigation, Reduced Motion und die Mindesthöhe. Verhaltensnahe Seiten prüft
`TestUIWalk` und dabei auf jeder Seite: Jedes Feld hat eine Beschriftung,
jede Schaltfläche und jeder Link einen Namen, jede Tabelle Kopfzellen, und
keine Überschriftenebene wird übersprungen.
