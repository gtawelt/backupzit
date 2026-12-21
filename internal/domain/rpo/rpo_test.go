package rpo

import (
	"testing"
	"time"
)

func TestEvaluate(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	created := now.Add(-10 * time.Hour)
	good := now.Add(-90 * time.Minute)

	st := Evaluate(2, true, created, &good, now)
	if st.Missed || st.Age != 90*time.Minute || st.Hours != 2 {
		t.Fatalf("good backup within RPO: %+v", st)
	}
	old := now.Add(-3 * time.Hour)
	if st := Evaluate(2, true, created, &old, now); !st.Missed || st.Age != 3*time.Hour {
		t.Fatalf("old backup should miss RPO: %+v", st)
	}
	if st := Evaluate(2, true, created, nil, now); !st.Missed || st.Age != 0 {
		t.Fatalf("job without backup should miss after its own age: %+v", st)
	}
	if st := Evaluate(2, false, created, nil, now); st.Missed {
		t.Fatal("disabled job must not miss its RPO")
	}
	if st := Evaluate(0, true, created, nil, now); st.Missed {
		t.Fatal("job without RPO must not miss")
	}
}
