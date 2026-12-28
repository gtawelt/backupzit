package server

import (
	"testing"

	"github.com/max-zit/backupzit/internal/domain/readiness"
	"github.com/max-zit/backupzit/internal/server/core"
)

// Every reason has words in every language (TestCatalogs compares the
// others with Serbian) and a page that helps.
func TestReadinessReasonsAreTranslated(t *testing.T) {
	sr := languageByCode("sr")
	for _, r := range []readiness.Reason{readiness.NoBackup, readiness.NoMedium, readiness.NoAccess, readiness.AccessOutdated, readiness.TestFailed,
		readiness.SystemUnknown, readiness.AccessUnknown, readiness.NotTested, readiness.VMsOnly, readiness.RepositoryUnnamed, readiness.TestOld} {
		if text := readinessTexts[r]; text == "" || sr.msgs[text] == "" {
			t.Errorf("%s: %q is not translated", r, text)
		}
		rows := readinessRows([]core.Readiness{{AgentID: 7, State: r.State(), Reasons: []readiness.Reason{r}, TestRunID: 3}})
		if len(rows[0].Todo) != 1 || len(rows[0].Todo[0].Link) < 2 {
			t.Errorf("%s: no link: %+v", r, rows)
		}
	}
	if sr.msgs[checkReadiness] == "" {
		t.Error("the dashboard's name of the check is not translated")
	}
}

// What the console knows about packages made before their contents were
// recorded: that they exist, not what is in them.
func TestBackupAccess(t *testing.T) {
	id, other := "11111111111111111111111111111111", "22222222222222222222222222222222"
	tgt := Target{ID: 4, Kind: "sftp", URL: "sftp://nas/b", SFTPPassword: "p", RecoveryKey: "k", Encrypted: true}
	b := machineBackup{TargetID: 4, URL: "sftp://nas/b/pc", RepoID: id}
	key := recoveryRepo{TargetID: 4, URL: b.URL}.Key()
	fp := map[int64]string{4: credentialsFingerprint(tgt)}
	pkg := func(targets, entries map[string]string) accessRecord {
		r := accessRecord{Targets: fp, Entries: entries}
		if targets != nil {
			r.Targets = map[int64]string{4: "changed"}
		}
		return r
	}
	changed := map[string]string{}
	sheet := map[int64]sheetRecord{4: {Fingerprint: sheetFingerprint(tgt)}}
	plain := tgt
	plain.Encrypted = false
	for _, c := range []struct {
		name     string
		target   Target
		packages []accessRecord
		sheets   map[int64]sheetRecord
		want     readiness.Access
	}{
		{"nothing", tgt, nil, nil, readiness.AccessNone},
		{"package", tgt, []accessRecord{pkg(nil, map[string]string{key: id})}, nil, readiness.AccessPackage},
		{"package of an agent without an ID", tgt, []accessRecord{pkg(nil, map[string]string{key: ""})}, nil, readiness.AccessPackage},
		{"package for another computer", tgt, []accessRecord{pkg(nil, map[string]string{"4|other": id})}, nil, readiness.AccessNone},
		{"package of another repository", tgt, []accessRecord{pkg(nil, map[string]string{key: other})}, nil, readiness.AccessStale},
		{"package with old credentials", tgt, []accessRecord{pkg(changed, map[string]string{key: id})}, nil, readiness.AccessStale},
		{"old record", tgt, []accessRecord{pkg(nil, nil)}, nil, readiness.AccessUnproven},
		{"old record with old credentials", tgt, []accessRecord{pkg(changed, nil)}, nil, readiness.AccessStale},
		{"an old and a new package", tgt, []accessRecord{pkg(changed, nil), pkg(nil, map[string]string{key: id})}, nil, readiness.AccessPackage},
		{"sheet", tgt, nil, sheet, readiness.AccessSheet},
		{"sheet beside an old record", tgt, []accessRecord{pkg(nil, nil)}, sheet, readiness.AccessSheet},
		{"sheet with another key", tgt, nil, map[int64]sheetRecord{4: {Fingerprint: "x"}}, readiness.AccessStale},
		{"sheet of a storage that is no longer encrypted", plain, nil, sheet, readiness.AccessNone},
	} {
		if got := backupAccess(b, c.target, c.packages, c.sheets); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
