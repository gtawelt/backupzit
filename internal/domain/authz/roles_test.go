package authz

import "testing"

func TestRoleMatrix(t *testing.T) {
	for _, tc := range []struct {
		role string
		perm Perm
		want bool
	}{
		{"admin", PermUsers, true}, {"admin", PermStorage, true},
		{"operator", PermJobs, true}, {"operator", PermStorage, false}, {"operator", PermUsers, false},
		{"restore", PermRestore, true}, {"restore", PermJobs, false},
		{"admin", PermRestoreOther, true}, {"operator", PermRestoreOther, false}, {"restore", PermRestoreOther, false}, {"viewer", PermRestoreOther, false},
		{"viewer", PermView, true}, {"viewer", PermRun, false},
		{"unknown", PermView, false}, {"", PermView, false},
	} {
		if got := Allows(tc.role, tc.perm); got != tc.want {
			t.Errorf("Allows(%q,%q) = %t; want %t", tc.role, tc.perm, got, tc.want)
		}
	}
}

func TestRolesAreKnownAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Roles {
		if r.Key == "" || seen[r.Key] {
			t.Fatalf("empty or duplicate role key %q", r.Key)
		}
		seen[r.Key] = true
		if got, ok := RoleByKey(r.Key); !ok || got.Key != r.Key {
			t.Errorf("RoleByKey(%q) failed", r.Key)
		}
	}
}
