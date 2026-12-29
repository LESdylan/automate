package domain

import (
	"testing"
	"time"
)

func TestRecords(t *testing.T) {
	at := time.Unix(1, 0).UTC()
	for _, c := range []struct {
		record interface{ Validate() error }
		ok     bool
	}{
		{SchedulerLease{Name: "tick", AcquiredAt: at, ValidUntil: at.Add(time.Second)}, true},
		{SchedulerLease{}, false},
		{SystemState{Mode: "NORMAL"}, true},
		{SystemState{Mode: "bad"}, false},
		{SystemState{Mode: "PAUSED", Paused: true}, false},
		{Cursor{Consumer: "n"}, true},
		{Cursor{}, false},
		{ResourceQuota{}, false},
		{ResourceReservation{}, false},
		{ResourceUsageLedger{}, false},
	} {
		if (c.record.Validate() == nil) != c.ok {
			t.Errorf("%+v", c.record)
		}
	}
}
