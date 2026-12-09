package server

import (
	"testing"

	"github.com/max-zit/backupzit/internal/agentcap"
)

func TestVMwareDiskExclusionNeedsForkAgent(t *testing.T) {
	official := Agent{Version: "0.72.0"}
	fork := Agent{Version: "0.72.0-gtawelt.1"}
	if !agentOlder(official, agentcap.VMwareDiskExclude) {
		t.Error("an official 0.72 agent would silently back up every disk")
	}
	if agentOlder(fork, agentcap.VMwareDiskExclude) {
		t.Error("the fork agent with the feature is refused")
	}
}
