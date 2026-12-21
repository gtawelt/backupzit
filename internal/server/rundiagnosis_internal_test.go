package server

import "testing"

func TestRunDiagnosisOnlyExplainsKnownErrors(t *testing.T) {
	cases := []struct {
		name   string
		errors []string
		want   string
	}{
		{"space", []string{"write pack: no space left on device"}, "The backup storage or the source probably ran out of space. Free space there, then run the backup again; existing restore points are not changed."},
		{"access", []string{"open C:\\Data: Access is denied."}, "Access was refused. Check the stored credentials and permissions for the source and storage, then run again."},
		{"network", []string{"upload failed: dial tcp 10.0.0.5:443: i/o timeout"}, "The source or the storage could not be reached. Check that the agent and the storage are reachable and that the connection is stable, then run again."},
		{"path", []string{"source /srv/data: no such file or directory"}, "A source path was not found. Check that it exists and is still included by the job, then run again."},
		{"unknown", []string{"snapshot 1234 not found"}, ""},
		{"no errors", nil, ""},
	}
	for _, tc := range cases {
		got := runDiagnosis(Run{Errors: tc.errors})
		if got != tc.want {
			t.Errorf("%s: diagnosis = %q, want %q", tc.name, got, tc.want)
		}
	}
}
