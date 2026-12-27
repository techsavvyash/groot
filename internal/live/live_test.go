package live

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/techsavvyash/groot/internal/delivery"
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

func TestModelGenerationPinsReadersAndPreservesOnlyMatchingBuckets(t *testing.T) {
	now := time.Now()
	metrics := New("shop")
	first := Catalog{Project: "shop", IRVersion: "2.0", IRSHA256: strings.Repeat("a", 64), Operations: []string{"operation:shop/pay"}}
	old := metrics.Activate(first)
	event := `{"operation":"operation:shop/pay","transport":"http","outcome":"success","durationSeconds":0.01}` + "\n"
	metrics.ReadGeneration(strings.NewReader(event), old)
	same := metrics.Activate(first)
	metrics.ReadGeneration(strings.NewReader(event), old)
	metrics.ReadGeneration(strings.NewReader(event), same)
	snapshot := metrics.Snapshot(now)
	if snapshot.Operations[0].Requests != 2 || snapshot.IRVersion != first.IRVersion || snapshot.IRSHA256 != first.IRSHA256 {
		t.Fatalf("same model: %+v", snapshot)
	}
	changed := first
	changed.IRSHA256 = strings.Repeat("b", 64)
	next := metrics.Activate(changed)
	metrics.ReadGeneration(strings.NewReader(event), same)
	metrics.ReadGeneration(strings.NewReader(event), next)
	snapshot = metrics.Snapshot(now)
	if snapshot.Operations[0].Requests != 1 || snapshot.IRSHA256 != changed.IRSHA256 {
		t.Fatalf("changed model: %+v", snapshot)
	}
	if err := CheckCatalog(snapshot, first); err == nil {
		t.Fatal("accepted mismatched model")
	}
	if err := CheckCatalog(snapshot, changed); err != nil {
		t.Fatal(err)
	}
}

func TestFingerprintUsesDeliveryIRBytesAndLegacySnapshotIsReadable(t *testing.T) {
	model := map[string]any{"irVersion": "2.0", "name": "shop", "operations": []any{}}
	actual, err := Fingerprint(model)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := delivery.Pretty(model)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(encoded)
	if actual != hex.EncodeToString(sum[:]) {
		t.Fatal("fingerprint differs from delivery IR")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	metrics := New("shop")
	metrics.Activate(Catalog{Project: "shop"})
	if err := Write(root, metrics.Snapshot(time.Now())); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Read(root, "shop", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckCatalog(snapshot, Catalog{Project: "shop", IRVersion: "2.0", IRSHA256: actual}); err == nil {
		t.Fatal("legacy snapshot must not match a fingerprinted model")
	}
}

func TestDrainingReaderCannotRecordAfterActivation(t *testing.T) {
	metrics := New("shop")
	old := metrics.Activate(Catalog{Project: "shop", IRVersion: "2.0", IRSHA256: strings.Repeat("a", 64), Operations: []string{"operation:shop/pay"}})
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() { metrics.ReadGeneration(reader, old); close(done) }()
	metrics.Activate(Catalog{Project: "shop", IRVersion: "2.0", IRSHA256: strings.Repeat("b", 64), Operations: []string{"operation:shop/pay"}})
	_, err := io.WriteString(writer, `{"operation":"operation:shop/pay","transport":"http","outcome":"success","durationSeconds":0.01}`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	writer.Close()
	<-done
	if got := metrics.Snapshot(time.Now()).Operations[0].Requests; got != 0 {
		t.Fatalf("old reader recorded %d events", got)
	}
}

func TestFingerprintFieldsMustAppearTogetherAndBeValid(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	now := time.Now()
	metrics := New("shop")
	metrics.Activate(Catalog{Project: "shop"})
	for _, pair := range [][2]string{{"2.0", ""}, {"", strings.Repeat("a", 64)}, {"2.0", "invalid"}, {"1.0", strings.Repeat("a", 64)}} {
		snapshot := metrics.Snapshot(now)
		snapshot.IRVersion, snapshot.IRSHA256 = pair[0], pair[1]
		if err := Write(root, snapshot); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(root, "shop", now); err == nil {
			t.Fatalf("accepted invalid fingerprint fields %#v", pair)
		}
	}
}
