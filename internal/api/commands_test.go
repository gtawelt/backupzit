package api

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestWithoutCommandOutput(t *testing.T) {
	raw := json.RawMessage(`[{"stage":"pre","output":"secret"},{"stage":"post","error":"failed","output":"token"}]`)
	gotRaw, gotErrs := WithoutCommandOutput(raw, []string{"plain", CommandOutputPrefix + "secret", "other"})
	got := CommandResults(gotRaw)
	if len(got) != 2 || got[0].Output != "" || got[1].Output != "" || got[1].Error != "failed" {
		t.Fatalf("command results not cleaned: %+v", got)
	}
	if want := []string{"plain", "other"}; !reflect.DeepEqual(gotErrs, want) {
		t.Fatalf("errors = %q, want %q", gotErrs, want)
	}

	raw = json.RawMessage("not json")
	errs := []string{"keep me"}
	gotRaw, gotErrs = WithoutCommandOutput(raw, errs)
	if string(gotRaw) != string(raw) || !reflect.DeepEqual(gotErrs, errs) {
		t.Fatalf("unrelated data changed: %q, %q", gotRaw, gotErrs)
	}
}
