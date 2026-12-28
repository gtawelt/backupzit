package mysqldb

import (
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
)

// The PITR chain of a job: the newest stored binary log and the oldest one
// a full backup needs (server-side store_sql decides with these).
func TestStoredState(t *testing.T) {
	at := func(hour int) time.Time { return time.Date(2026, 12, 1, hour, 0, 0, 0, time.UTC) }
	sns := []*repo.Snapshot{
		{SQL: &repo.SQLBackup{Engine: "mysql", Databases: []repo.SQLDatabase{
			{Name: "(binlog)", LastLSN: "mysql-bin.000008", Finish: at(2)},
			{Name: "shop", FirstLSN: "mysql-bin.000004:100", LastLSN: "mysql-bin.000004:500", Start: at(1)},
		}}},
		{SQL: &repo.SQLBackup{Engine: "mysql", Databases: []repo.SQLDatabase{
			{Name: "(binlog)", LastLSN: "mysql-bin.000010", Finish: at(4)},
			{Name: "shop", FirstLSN: "mysql-bin.000009:20", Start: at(3)},
		}}},
		// A SQL Server snapshot in the same job is not MySQL's business.
		{SQL: &repo.SQLBackup{Engine: "", Databases: []repo.SQLDatabase{
			{Name: "(binlog)", LastLSN: "mysql-bin.900000", Finish: at(6)},
			{Name: "shop", FirstLSN: "mysql-bin.000001:1", Start: at(5)},
		}}},
	}
	previous, from := StoredState(sns)
	if previous != "mysql-bin.000010" {
		t.Errorf("previous: %s", previous)
	}
	if from != "mysql-bin.000004" {
		t.Errorf("from: %s", from)
	}
	previous, from = StoredState(nil)
	if previous != "" || from != "" {
		t.Errorf("no snapshots: %q, %q", previous, from)
	}
}
