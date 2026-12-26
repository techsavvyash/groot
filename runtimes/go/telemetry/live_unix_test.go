//go:build unix

package telemetry

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func livePipe(t *testing.T) (*os.File, func(Observation), func()) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	fd, err := syscall.Dup(int(writer.Fd()))
	_ = writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	sink, closeSink := OpenLiveSink(strconv.Itoa(fd))
	if sink == nil {
		_ = syscall.Close(fd)
		t.Fatal("pipe did not produce a live sink")
	}
	t.Cleanup(closeSink)
	return reader, sink, closeSink
}

func TestLiveSinkUsesOnlyBoundedRecords(t *testing.T) {
	if sink, closeSink := OpenLiveSink(""); sink != nil {
		defer closeSink()
		t.Fatal("live sink enabled without a descriptor")
	}
	reader, sink, closeSink := livePipe(t)
	sink(Observation{OperationID: "operation:shipping/quote", Transport: "http", Outcome: Failed, Code: "groot.internal", Duration: time.Second})
	sink(Observation{OperationID: "https://example.org/private", Transport: "http", Outcome: Failed, Code: "private wrapper cause", Duration: time.Second})
	closeSink()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(data, &row); err != nil {
		t.Fatalf("invalid live record %q: %v", data, err)
	}
	if len(row) != 5 || row["operation"] != "operation:shipping/quote" || row["transport"] != "http" || row["outcome"] != "failed" || row["code"] != "groot.internal" || row["durationSeconds"] != float64(1) {
		t.Fatalf("unexpected live record %v", row)
	}
}

func TestLiveSinkNeverWaitsForReader(t *testing.T) {
	_, sink, _ := livePipe(t)
	complete := make(chan struct{})
	go func() {
		defer close(complete)
		event := Observation{OperationID: "operation:shipping/quote", Transport: "mcp", Outcome: Succeeded, Duration: time.Millisecond}
		for range 50000 {
			sink(event)
		}
	}()
	select {
	case <-complete:
	case <-time.After(5 * time.Second):
		t.Fatal("live sink blocked while the pipe was full")
	}
}
