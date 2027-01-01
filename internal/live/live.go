// Package live aggregates sanitized observations from development hosts.
package live

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/techsavvyash/groot/internal/filetree"
	schema "github.com/techsavvyash/groot/spec/observations/v1"
)

const (
	Path    = filetree.TempPath + "/live.json"
	window  = 60
	bins    = 260
	maxLine = 4096
)

type Event struct {
	Operation       string  `json:"operation"`
	Transport       string  `json:"transport"`
	Outcome         string  `json:"outcome"`
	Code            string  `json:"code,omitempty"`
	DurationSeconds float64 `json:"durationSeconds"`
}

type Code struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

type Operation struct {
	ID         string  `json:"id"`
	Requests   int     `json:"requests"`
	Success    int     `json:"success"`
	Rejected   int     `json:"rejected"`
	Failed     int     `json:"failed"`
	P50Seconds float64 `json:"p50Seconds"`
	P95Seconds float64 `json:"p95Seconds"`
	P99Seconds float64 `json:"p99Seconds"`
	Errors     []Code  `json:"errors"`
}

type Snapshot struct {
	Version       int         `json:"version"`
	IRVersion     string      `json:"irVersion,omitempty"`
	IRSHA256      string      `json:"irSha256,omitempty"`
	Project       string      `json:"project"`
	GeneratedAt   time.Time   `json:"generatedAt"`
	WindowSeconds int         `json:"windowSeconds"`
	Operations    []Operation `json:"operations"`
}

type Catalog struct {
	IRVersion  string
	IRSHA256   string
	Project    string
	Operations []string
	Codes      []string
}

type bucket struct {
	second                    int64
	success, rejected, failed int
	bins                      map[int]int
	codes                     map[string]int
}

type Metrics struct {
	generation  uint64
	irVersion   string
	irSHA256    string
	mu          sync.Mutex
	project     string
	active      map[string]map[int64]*bucket
	activeCodes map[string]bool
}

func New(project string) *Metrics {
	return &Metrics{project: project, active: map[string]map[int64]*bucket{}}
}

func (metrics *Metrics) Activate(catalog Catalog) uint64 {
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	if (catalog.Project != "" && metrics.project != catalog.Project) || metrics.irVersion != catalog.IRVersion || metrics.irSHA256 != catalog.IRSHA256 {
		if catalog.Project != "" {
			metrics.project = catalog.Project
		}
		metrics.active = map[string]map[int64]*bucket{}
	}
	next := map[string]map[int64]*bucket{}
	for _, id := range catalog.Operations {
		if old := metrics.active[id]; old != nil {
			next[id] = old
		} else {
			next[id] = map[int64]*bucket{}
		}
	}
	metrics.active = next
	metrics.activeCodes = catalogCodes(catalog)
	metrics.irVersion, metrics.irSHA256 = catalog.IRVersion, catalog.IRSHA256
	metrics.generation++
	return metrics.generation
}

func catalogCodes(catalog Catalog) map[string]bool {
	codes := map[string]bool{
		"groot.internal": true, "groot.invalid_request": true, "groot.tool_failed": true,
		"system.internal": true, "system.unavailable": true, "system.invalid": true,
		"transport.invalid_input": true, "internal": true, "invalid_input": true, "unavailable": true,
	}
	for _, code := range catalog.Codes {
		if validCode(code) {
			codes[code] = true
		}
	}
	return codes
}

func validCode(code string) bool {
	if len(code) == 0 || len(code) > 80 || code[0] < 'a' || code[0] > 'z' {
		return false
	}
	for _, character := range code {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || strings.ContainsRune("._-", character) {
			continue
		}
		return false
	}
	return true
}

func (metrics *Metrics) Record(event Event, now time.Time) {
	metrics.record(event, now, 0)
}

func (metrics *Metrics) record(event Event, now time.Time, generation uint64) {
	if event.Transport != "http" && event.Transport != "mcp" || math.IsNaN(event.DurationSeconds) || math.IsInf(event.DurationSeconds, 0) ||
		event.DurationSeconds < 0 || event.DurationSeconds > 3600 {
		return
	}
	if event.Outcome != "success" && event.Outcome != "rejected" && event.Outcome != "failed" {
		return
	}
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	if generation != 0 && generation != metrics.generation {
		return
	}
	operation := metrics.active[event.Operation]
	if operation == nil {
		return
	}
	second := now.Unix()
	slot := second % window
	current := operation[slot]
	if current != nil && current.second > second {
		return
	}
	if current == nil || current.second != second {
		current = &bucket{second: second, bins: map[int]int{}, codes: map[string]int{}}
		operation[slot] = current
	}
	switch event.Outcome {
	case "success":
		current.success++
	case "rejected":
		current.rejected++
	case "failed":
		current.failed++
	}
	index := 0
	if event.DurationSeconds > 0 {
		index = 1 + int(math.Ceil(math.Log(math.Max(1e-6, event.DurationSeconds)/1e-6)/math.Log(1.1)))
		index = min(index, bins-1)
	}
	current.bins[index]++
	if event.Outcome != "success" && metrics.activeCodes[event.Code] &&
		(len(current.codes) < 32 || current.codes[event.Code] > 0) {
		current.codes[event.Code]++
	}
}

func (metrics *Metrics) Read(input io.Reader) { metrics.read(input, 0) }

// ReadGeneration accepts observations only while their process remains active.
func (metrics *Metrics) ReadGeneration(input io.Reader, generation uint64) {
	metrics.read(input, generation)
}

func (metrics *Metrics) read(input io.Reader, generation uint64) {
	reader := bufio.NewReaderSize(input, maxLine)
	oversize := false
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			oversize = true
			continue
		}
		if !oversize && len(line) > 0 {
			var incoming struct {
				Operation       string   `json:"operation"`
				Transport       string   `json:"transport"`
				Outcome         string   `json:"outcome"`
				Code            string   `json:"code"`
				DurationSeconds *float64 `json:"durationSeconds"`
			}
			decoder := json.NewDecoder(bytes.NewReader(line))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&incoming) == nil && incoming.DurationSeconds != nil && decoder.Decode(new(any)) == io.EOF {
				metrics.record(Event{incoming.Operation, incoming.Transport, incoming.Outcome, incoming.Code, *incoming.DurationSeconds}, time.Now(), generation)
			}

		}
		oversize = false
		if err != nil {
			return
		}
	}
}

func (metrics *Metrics) Snapshot(now time.Time) Snapshot {
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	result := Snapshot{Version: 1, IRVersion: metrics.irVersion, IRSHA256: metrics.irSHA256, Project: metrics.project, GeneratedAt: now.UTC(), WindowSeconds: window, Operations: []Operation{}}
	for _, id := range slices.Sorted(maps.Keys(metrics.active)) {
		record := Operation{ID: id, Errors: []Code{}}
		codes := map[string]int{}
		histogram := [bins]int{}
		for _, bucket := range metrics.active[id] {
			if bucket.second <= now.Unix()-window || bucket.second > now.Unix() {
				continue
			}
			record.Success += bucket.success
			record.Rejected += bucket.rejected
			record.Failed += bucket.failed
			for bin, count := range bucket.bins {
				histogram[bin] += count
			}
			for code, count := range bucket.codes {
				codes[code] += count
			}
		}
		record.Requests = record.Success + record.Rejected + record.Failed
		record.P50Seconds = percentile(histogram, record.Requests, 0.50)
		record.P95Seconds = percentile(histogram, record.Requests, 0.95)
		record.P99Seconds = percentile(histogram, record.Requests, 0.99)
		for code, count := range codes {
			record.Errors = append(record.Errors, Code{code, count})
		}
		slices.SortFunc(record.Errors, func(a, b Code) int {
			if a.Count != b.Count {
				if a.Count > b.Count {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Code, b.Code)
		})
		if len(record.Errors) > 5 {
			record.Errors = record.Errors[:5]
		}
		result.Operations = append(result.Operations, record)
	}
	return result
}

func percentile(histogram [bins]int, count int, quantile float64) float64 {
	if count == 0 {
		return 0
	}
	wanted := int(math.Ceil(float64(count) * quantile))
	for i, frequency := range histogram {
		wanted -= frequency
		if wanted <= 0 {
			if i == 0 {
				return 0
			}
			return math.Min(1e-6*math.Pow(1.1, float64(i-1)), 3600)
		}
	}
	return 0
}

func Write(root *os.Root, snapshot Snapshot) error {
	old, err := filetree.Read(root, Path)
	if err != nil {
		return err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	next := filetree.ExistingFile(append(data, '\n'), 0600)
	return filetree.Apply(root, []filetree.Change{{Path: Path, Old: old, New: next}})
}

var snapshotSchema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var model jsonschema.Schema
	if err := json.Unmarshal(schema.LiveSchema, &model); err != nil {
		return nil, err
	}
	return model.Resolve(nil)
})

// Fingerprint hashes the same indented JSON bytes used for the delivery IR.
func Fingerprint(model any) (string, error) {
	data, err := json.MarshalIndent(model, "", "  ")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append(data, '\n'))
	return hex.EncodeToString(sum[:]), nil
}

func CheckCatalog(snapshot Snapshot, catalog Catalog) error {
	if catalog.IRVersion != "" && (snapshot.IRVersion != catalog.IRVersion || snapshot.IRSHA256 != catalog.IRSHA256) {
		return errors.New("live development snapshot does not match the current application model")
	}
	codes := catalogCodes(catalog)
	ids := map[string]bool{}
	for _, id := range catalog.Operations {
		ids[id] = true
	}
	for _, operation := range snapshot.Operations {
		if !ids[operation.ID] {
			return errors.New("unknown operation in live development snapshot")
		}
		for _, code := range operation.Errors {
			if !codes[code.Code] {
				return errors.New("unknown error code in live development snapshot")
			}
		}
	}
	return nil
}

func Read(root *os.Root, project string, now time.Time) (Snapshot, error) {
	var snapshot Snapshot
	file, err := filetree.Read(root, Path)
	if err != nil {
		return snapshot, err
	}
	if !file.Exists() {
		return snapshot, errors.New("no live development snapshot. Start groot dev")
	}
	if len(file.Data) > 4*1024*1024 {
		return snapshot, errors.New("invalid live development snapshot")
	}
	resolved, err := snapshotSchema()
	if err != nil {
		return snapshot, errors.New("live development snapshot schema is unavailable")
	}
	var document map[string]any
	if err := json.Unmarshal(file.Data, &document); err != nil || resolved.Validate(document) != nil {
		return snapshot, errors.New("invalid live development snapshot")
	}
	decoder := json.NewDecoder(bytes.NewReader(file.Data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil || decoder.Decode(new(any)) != io.EOF ||
		snapshot.Version != 1 || snapshot.Project != project || snapshot.WindowSeconds != window || snapshot.Operations == nil ||
		snapshot.GeneratedAt.IsZero() || snapshot.GeneratedAt.After(now.Add(2*time.Second)) {
		return snapshot, errors.New("invalid live development snapshot")
	}
	if now.Sub(snapshot.GeneratedAt) > window*time.Second {
		return snapshot, errors.New("live development snapshot is stale. Start groot dev")
	}
	ids := map[string]bool{}
	for _, operation := range snapshot.Operations {
		if !strings.HasPrefix(operation.ID, "operation:") || ids[operation.ID] || operation.Errors == nil ||
			operation.Success < 0 || operation.Rejected < 0 || operation.Failed < 0 || operation.Requests != operation.Success+operation.Rejected+operation.Failed ||
			operation.P50Seconds < 0 || operation.P95Seconds < operation.P50Seconds || operation.P99Seconds < operation.P95Seconds || operation.P99Seconds > 3600 || len(operation.Errors) > 5 {
			return snapshot, errors.New("invalid live operation summary")
		}
		ids[operation.ID] = true
		seenCodes := map[string]bool{}
		for _, code := range operation.Errors {
			if seenCodes[code.Code] || !validCode(code.Code) || code.Count < 1 || code.Count > operation.Failed+operation.Rejected {
				return snapshot, errors.New("invalid live error summary")
			}
			seenCodes[code.Code] = true
		}
	}
	return snapshot, nil
}
