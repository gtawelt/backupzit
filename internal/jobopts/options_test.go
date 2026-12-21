package jobopts

import (
	"testing"

	"github.com/max-zit/backupzit/internal/api"
)

func TestValidate(t *testing.T) {
	var good Options
	if err := good.Validate(); err != nil {
		t.Fatalf("zero options invalid: %v", err)
	}
	for _, bad := range []Options{
		{LimitMBps: 100001},
		{LimitFrom: 24},
		{PreCommand: string([]byte{0})},
		{SQLEngine: "oracle"},
		{SQLLogMinutes: 4},
		{Compression: "zip"},
		{Window: true, WindowFrom: 2, WindowTo: 2},
		{RPOHours: 8761},
		{MaxHours: 721},
		{CommandMinutes: 1441},
		{FileReaders: 17},
		{VSSMode: "sometimes"},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("invalid options accepted: %+v", bad)
		}
	}
}

func TestApplyAndWindow(t *testing.T) {
	o := Options{LimitMBps: 2, LimitFrom: 1, LimitTo: 3, Compression: "fast",
		FileReaders: 4, PreCommand: "before", PostCommand: "after"}
	var run api.Run
	o.Apply(&run, api.KindBackup)
	if run.Limit == nil || run.Limit.BytesPerSec != 2<<20 || run.Limit.FromHour != 1 || run.Limit.ToHour != 3 {
		t.Fatalf("limit not applied: %+v", run.Limit)
	}
	if run.Repository.Compression != "fast" || run.FileReaders != 4 || run.PreCommand != "before" || run.CommandSeconds != 1800 {
		t.Fatalf("run options not applied: %+v", run)
	}
	if !o.HasCommands() || o.LimitText() == "no limit" {
		t.Fatalf("text helpers differ: %v %q", o.HasCommands(), o.LimitText())
	}

	o = Options{Window: true, WindowFrom: 22, WindowTo: 6}
	if !o.InWindow(23) || !o.InWindow(5) || o.InWindow(12) || o.WindowText() != "22:00–06:00" {
		t.Fatalf("window differs: %v %v %v %q", o.InWindow(23), o.InWindow(5), o.InWindow(12), o.WindowText())
	}
}

func TestM365Helpers(t *testing.T) {
	o := Options{M365NoMail: true, M365NoOneDrive: true, M365SharePoint: true}
	if o.M365Accounts() || len(o.M365Items()) != 1 {
		t.Fatalf("M365 helpers differ: %v %v", o.M365Accounts(), o.M365Items())
	}
	o.ClearM365()
	if !o.M365Accounts() || o.M365SharePoint || len(o.M365Items()) != 2 {
		t.Fatalf("ClearM365 differs: %+v", o)
	}
}
