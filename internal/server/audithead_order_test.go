package server

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestAuditHeadNeverGoesBack(t *testing.T) {
	s := &Store{auditHeadFile: filepath.Join(t.TempDir(), "audit-head.json")}
	s.writeAuditHead(auditHead{ID: 11, Hash: "h11"})
	s.writeAuditHead(auditHead{ID: 10, Hash: "h10"})
	if h, ok := s.readAuditHead(); !ok || h.ID != 11 || h.Hash != "h11" {
		t.Fatalf("head %+v %v", h, ok)
	}
	var wg sync.WaitGroup
	for i := int64(12); i < 60; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			s.writeAuditHead(auditHead{ID: id, Hash: "h"})
		}(i)
	}
	wg.Wait()
	if h, ok := s.readAuditHead(); !ok || h.ID != 59 {
		t.Fatalf("after parallel writes: %+v %v", h, ok)
	}
	if left, _ := filepath.Glob(s.auditHeadFile + ".*"); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}
