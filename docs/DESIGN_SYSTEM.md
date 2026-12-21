# BackupZit Designsystem

Dieses Dokument beschreibt die gemeinsamen Regeln der Web-Konsole. Es führt
keine zweite Stilbibliothek ein: die zentrale Quelle bleibt
`internal/server/static/style.css`, die Templates bleiben servergerendert.

## Farben und Themen

`--bz-*` sind die kanonischen Tokens. Die bisherigen Namen wie `--bg`,
`--panel` und `--ok` sind Übergangs-Aliase darauf. Neue Regeln verwenden
`--bz-*` oder einen vorhandenen semantischen Alias, keine hexadezimalen Farben
für Zustände.

| Zweck | Tokens |
|---|---|
| Flächen | `--bz-bg`, `--bz-panel`, `--bz-panel-2` |
| Text und Linien | `--bz-text`, `--bz-muted`, `--bz-line`, `--bz-line-2` |
| Akzent und Fokus | `--bz-accent`, `--bz-accent-hover`, `--bz-accent-soft`, `--bz-accent-text` |
| Navigation | `--bz-side`, `--bz-side-text`, `--bz-side-muted`, `--bz-side-hover`, `--bz-side-on` |
| Status | `--bz-ok`, `--bz-warn`, `--bz-bad`, `--bz-info` mit jeweiligem `*-bg` |
| Rollen | `--bz-role-admin-fg`, `--bz-role-admin-bg` |

Light ist das Fundament in `:root`. Dark überschreibt nur die `--bz-*`-Werte,
einmal für die Systemeinstellung und einmal für die gespeicherte Auswahl.
Beide Dark-Wege müssen dieselben Werte tragen; `TestConsoleTextTokensMeetWCAGAA`
prüft das.

Textpaare erreichen mindestens 4.5:1. Zustände werden nie nur durch Farbe
übermittelt: Badges tragen Text und einen Punkt, Hinweise behalten ihre
Überschrift. Die gedämpfte Textfarbe ist absichtlich dunkler beziehungsweise
heller als reines Grau, damit sie auch auf `--bz-bg` und der Sidebar lesbar
bleibt. Chartfarben sind dieselben Statusfarben wie im Rest der Oberfläche.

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
beisammen. `TestConsoleTextTokensMeetWCAGAA` prüft die zentralen Kontraste.
`TestConsoleHasKeyboardEntryAndMotionPreference` prüft Skip-Link,
Navigation und Reduced Motion. Verhaltensnahe Seiten prüft weiterhin
`TestUIWalk`.
