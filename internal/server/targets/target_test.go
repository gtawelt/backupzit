package targets

import "testing"

func TestTargetRules(t *testing.T) {
	for _, tc := range []struct {
		target Target
		local  bool
		immut  bool
		upload int
	}{
		{Target{Kind: "local"}, true, false, 2},
		{Target{Kind: "usb"}, true, false, 2},
		{Target{Kind: "s3", Uploads: 8}, false, false, 8},
		{Target{Kind: "s3", S3LockDays: 3}, false, true, 4},
		{Target{Kind: "hardened", URL: "hardened://h/p"}, false, true, 4},
		{Target{Kind: "sftp", Uploads: 8}, false, false, 2},
	} {
		if got := tc.target.Local(); got != tc.local {
			t.Errorf("%+v local = %t; want %t", tc.target, got, tc.local)
		}
		if got := tc.target.Immutable(); got != tc.immut {
			t.Errorf("%+v immutable = %t; want %t", tc.target, got, tc.immut)
		}
		if got := tc.target.UploadCount(); got != tc.upload {
			t.Errorf("%+v uploads = %d; want %d", tc.target, got, tc.upload)
		}
	}
}
