package storage

import (
	"testing"
	"time"
)

func TestEnqueueRejectsInvalidScheduleBeforeWrite(t *testing.T) {
	event := Event{ID: "scheduled", Workspace: "north", Type: "reminder", Version: 1, Payload: []byte("{}")}
	for _, options := range [][]EnqueueOptions{
		{{}, {}},
		{{DeliverAfter: time.Date(0, 12, 31, 0, 0, 0, 0, time.UTC)}},
		{{DeliverAfter: time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)}},
	} {
		if err := Enqueue(t.Context(), nil, event, options...); err == nil {
			t.Errorf("accepted invalid enqueue options %+v", options)
		}
	}
}
