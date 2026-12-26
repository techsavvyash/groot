//go:build unix

package telemetry

import (
	"encoding/json"
	"regexp"
	"strconv"
	"sync"
	"syscall"
)

var liveOperation = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)
var liveCode = regexp.MustCompile(`^[a-z][a-z0-9_.-]*$`)

// OpenLiveSink adopts a passed pipe descriptor for local dev observations.
// Each write is a single bounded, nonblocking NDJSON record.
func OpenLiveSink(value string) (func(Observation), func()) {
	fd, err := strconv.Atoi(value)
	if err != nil || fd < 3 {
		return nil, func() {}
	}
	var info syscall.Stat_t
	if syscall.Fstat(fd, &info) != nil || info.Mode&syscall.S_IFMT != syscall.S_IFIFO || syscall.SetNonblock(fd, true) != nil {
		return nil, func() {}
	}
	var access sync.RWMutex
	open := true
	return func(event Observation) {
			if len(event.OperationID) > 160 || !liveOperation.MatchString(event.OperationID) || (event.Transport != "http" && event.Transport != "mcp") {
				return
			}
			if event.Outcome != Succeeded && event.Outcome != Rejected && event.Outcome != Failed {
				return
			}
			code := event.Code
			if len(code) > 80 || !liveCode.MatchString(code) {
				code = ""
			}
			data, err := json.Marshal(struct {
				Operation       string  `json:"operation"`
				Transport       string  `json:"transport"`
				Outcome         Outcome `json:"outcome"`
				Code            string  `json:"code,omitempty"`
				DurationSeconds float64 `json:"durationSeconds"`
			}{event.OperationID, event.Transport, event.Outcome, code, event.Duration.Seconds()})
			if err != nil || len(data) >= 512 || !access.TryRLock() {
				return
			}
			defer access.RUnlock()
			if open {
				_, _ = syscall.Write(fd, append(data, '\n'))
			}
		}, func() {
			access.Lock()
			defer access.Unlock()
			if open {
				open = false
				_ = syscall.Close(fd)
			}
		}
}
