package live

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestPrivateRollingSummaryAndValidation(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	now := time.Date(2026, 8, 3, 1, 2, 3, 0, time.UTC)
	metrics := New("shop")
	catalog := Catalog{Project: "shop", Operations: []string{"operation:shop/pay"}, Codes: []string{"shop.unavailable"}}
	metrics.Activate(catalog)
	id := "operation:shop/pay"
	metrics.Record(Event{id, "http", "success", "", 0.002}, now)
	metrics.Record(Event{id, "http", "failed", "shop.unavailable", 0.2}, now.Add(-time.Second))
	metrics.Record(Event{id, "mcp", "rejected", "raw-private-value", 0.01}, now)
	metrics.Record(Event{id, "mcp", "success", "", 0.002}, now.Add(-61*time.Second))
	metrics.Record(Event{"operation:shop/unknown", "http", "success", "", 1}, now)
	snapshot := metrics.Snapshot(now)
	if len(snapshot.Operations) != 1 {
		t.Fatalf("unexpected operations: %+v", snapshot)
	}
	record := snapshot.Operations[0]
	if record.Requests != 3 || record.Success != 1 || record.Failed != 1 || record.Rejected != 1 ||
		len(record.Errors) != 1 || record.Errors[0].Code != "shop.unavailable" || record.P99Seconds <= record.P50Seconds {
		t.Fatalf("unexpected summary: %+v", record)
	}
	if err := Write(root, snapshot); err != nil {
		t.Fatal(err)
	}
	info, err := root.Stat(Path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot permissions: %v %v", info, err)
	}
	data, err := root.ReadFile(Path)
	if err != nil || strings.Contains(string(data), "raw-private-value") {
		t.Fatal("private value persisted")
	}
	read, err := Read(root, "shop", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckCatalog(read, catalog); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root, "shop", now.Add(61*time.Second)); err == nil {
		t.Fatal("stale snapshot accepted")
	}
	if err := root.WriteFile(Path, []byte(`{"version":1,"raw":"private-canary"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root, "shop", now); err == nil || strings.Contains(err.Error(), "private-canary") {
		t.Fatalf("unsafe or absent diagnostic: %v", err)
	}
}

func TestObservationReaderDropsInvalidInputs(t *testing.T) {
	metrics := New("shop")
	metrics.Activate(Catalog{Operations: []string{"operation:shop/pay"}})
	metrics.Read(strings.NewReader(strings.Repeat("x", maxLine*2) + "\n" +
		`{"operation":"operation:shop/pay","durationSeconds":0,"transport":"mcp","outcome":"success"}` + "\n" +
		`{"operation":"operation:shop/pay","transport":"mcp","outcome":"success"}` + "\n" +
		`{"operation":"operation:shop/pay","durationSeconds":0,"transport":"mcp","outcome":"success","raw":"private"}` + "\n"))
	if got := metrics.Snapshot(time.Now()).Operations[0].Requests; got != 1 {
		t.Fatalf("got %d accepted events, want 1", got)
	}
}
