package authz

import (
	"testing"
	"time"
)

func TestLoginProtectionValidateAndBlock(t *testing.T) {
	x := DefaultLoginProtection
	if err := x.Validate(); err != nil {
		t.Fatalf("default invalid: %v", err)
	}
	if x.BlockFor(1) != 30*time.Minute || x.BlockFor(3) != 2*time.Hour || x.BlockFor(20) != MaxBlock {
		t.Fatalf("progressive blocks: %v %v %v", x.BlockFor(1), x.BlockFor(3), x.BlockFor(20))
	}
	x.Progressive = false
	if x.BlockFor(5) != 30*time.Minute {
		t.Fatalf("non-progressive block: %v", x.BlockFor(5))
	}
	x = DefaultLoginProtection
	x.TrustedNetworks = []string{"not-a-network"}
	if x.Validate() == nil {
		t.Fatal("invalid network accepted")
	}
}

func TestNetworkLists(t *testing.T) {
	list := SplitNetworks("10.0.0.1\n192.168.10.0/24")
	if !InPrefixes("192.168.10.77", list) || InPrefixes("192.168.11.1", list) {
		t.Fatal("CIDR membership differs")
	}
}
