package fullmodel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/config"
	"github.com/techsavvyash/groot/runtimes/go/fault"
)

// mutateFixture keeps most of a published model intact while changing graph
// declarations and references. This reaches semantic validation, unlike mostly
// malformed random JSON.
func mutateFixture(t *testing.T, selector byte, mutations []byte) row {
	t.Helper()
	lang := "go"
	if selector&1 != 0 {
		lang = "typescript"
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "model", lang+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var model row
	if err := json.Unmarshal(data, &model); err != nil {
		t.Fatal(err)
	}
	for i := 0; i+2 < len(mutations) && i < 96; i += 3 {
		section := sections[int(mutations[i])%len(sections)]
		entries, ok := model[section].([]any)
		if !ok || len(entries) == 0 {
			continue
		}
		index := int(mutations[i+1]) % len(entries)
		item, ok := entries[index].(map[string]any)
		if !ok {
			continue
		}
		switch mutations[i+2] % 8 {
		case 0:
			entries = append(entries, item)
			model[section] = entries
		case 1:
			model[section] = append(entries[:index:index], entries[index+1:]...)
		case 2:
			item["id"] = "invalid"
		case 3:
			item["moduleId"] = "module:missing"
		case 4:
			item["portIds"] = []any{"port:missing/inbound/Missing"}
		case 5:
			delete(item, "id")
		case 6:
			item["source"] = row{"file": "../outside", "line": -1}
		case 7:
			item["unexpected"] = true
		}
	}
	return model
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func canonical(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Check the public IR against the runtime's independent field validator.
// Only an omitted details member can express an error without details.
func FuzzFaultDetails(f *testing.F) {
	for _, sample := range []struct {
		key, kind string
		count     byte
	}{
		{"limit", "integer", 1}, {"amount", "number", 16}, {"currency", "string", 17},
		{"allowed", "boolean", 2}, {"__proto__", "string", 1}, {"price.amount", "number", 1},
		{"reason", "object", 1}, {"", "", 0}, {"constructor", "integer", 1},
	} {
		f.Add(sample.key, sample.kind, sample.count)
	}
	f.Fuzz(func(t *testing.T, key, kind string, count byte) {
		if len(key) > 256 || len(kind) > 128 {
			return
		}
		model := mutateFixture(t, count, nil)
		details := fault.Details{}
		shape := row{}
		for i := 0; i < int(count)%19; i++ {
			name, value := key, kind
			if i > 0 {
				name, value = fmt.Sprintf("field%d", i), "integer"
			}
			details[name], shape[name] = value, value
		}
		rows(model, "errors")[0]["details"] = shape
		err := Validate(model)
		if want := len(details) > 0 && fault.ValidDetails(details); (err == nil) != want {
			t.Fatalf("IR disagrees with runtime on %#v: expected valid=%t, got %v", shape, want, err)
		}
	})
}

func FuzzValidateFixture(f *testing.F) {
	f.Add(byte(0), []byte{})
	f.Add(byte(1), []byte{1, 0, 0, 5, 1, 3})
	f.Fuzz(func(t *testing.T, selector byte, mutations []byte) {
		model := mutateFixture(t, selector, mutations)
		before := canonical(t, model)
		first := errorText(Validate(model))
		for i := 0; i < 4; i++ {
			if got := errorText(Validate(model)); got != first {
				t.Fatalf("validation is nondeterministic: %q != %q", first, got)
			}
		}
		if !bytes.Equal(before, canonical(t, model)) {
			t.Fatal("Validate changed its input")
		}
		if first == "" {
			normalized, err := Normalize(model)
			if err != nil || Validate(normalized) != nil {
				t.Fatalf("valid model did not survive normalization: %v", err)
			}
		}
	})
}

func FuzzBuildFixture(f *testing.F) {
	root := f.TempDir()
	f.Add(byte(0), []byte{})
	f.Add(byte(1), []byte{2, 0, 1, 9, 0, 4})
	f.Add(byte(2), []byte("1.0"))
	f.Add(byte(4), []byte("other-app"))
	f.Add(byte(7), []byte("go"))
	f.Add(byte(0), []byte{6, 0, 1})
	f.Add(byte(8), []byte{12})
	f.Fuzz(func(t *testing.T, selector byte, mutations []byte) {
		native := mutateFixture(t, selector, mutations)
		base := mutateFixture(t, selector, nil)
		var definitions []config.Definition
		if err := json.Unmarshal(canonical(t, base["configuration"]), &definitions); err != nil {
			t.Fatal(err)
		}
		conflict := !bytes.Equal(canonical(t, native["configuration"]), canonical(t, base["configuration"]))
		if selector&8 != 0 && len(mutations) != 0 {
			native[sections[int(mutations[0])%len(sections)]] = nil
			conflict = true
		}
		if key := []string{"", "irVersion", "name", "language"}[(selector>>1)&3]; key != "" && len(mutations) != 0 {
			given := string(mutations[:min(len(mutations), 128)])
			conflict = conflict || given != base[key]
			native[key] = given
		}
		before := canonical(t, native)
		first, err1 := Build(root, "checkout", text(base, "language"), native, definitions)
		second, err2 := Build(root, "checkout", text(base, "language"), native, definitions)
		if conflict && err1 == nil {
			t.Fatal("compiler silently replaced conflicting native evidence")
		}
		if len(mutations) == 0 && err1 != nil {
			t.Fatalf("published fixture cannot build: %v", err1)
		}
		if errorText(err1) != errorText(err2) {
			t.Fatalf("build errors differ: %v / %v", err1, err2)
		}
		if !bytes.Equal(before, canonical(t, native)) {
			t.Fatal("Build changed native input")
		}
		if err1 != nil {
			return
		}
		if !bytes.Equal(canonical(t, first), canonical(t, second)) {
			t.Fatal("build output is nondeterministic")
		}
		if err := Validate(first); err != nil {
			t.Fatalf("Build returned invalid output: %v", err)
		}
		incomplete, ok := first["incomplete"].([]any)
		if !ok {
			t.Fatal("missing incomplete list")
		}
		names := make([]string, 0, len(incomplete))
		for _, v := range incomplete {
			names = append(names, fmt.Sprint(v))
		}
		if !slices.IsSorted(names) {
			t.Fatal("incomplete list is not sorted")
		}
	})
}

func FuzzNormalizeJSON(f *testing.F) {
	f.Add([]byte(`{"amount":12,"nested":[true,null,"hello"]}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"value": 1.0000000000000001}`))
	f.Add([]byte(`{"value": 9223372036854775808}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			return
		}
		var model row
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if decoder.Decode(&model) != nil {
			return
		}
		got, err := Normalize(model)
		if err != nil {
			return
		}
		again, err := Normalize(got)
		if err != nil {
			t.Fatalf("second normalization failed: %v", err)
		}
		if !bytes.Equal(canonical(t, got), canonical(t, again)) {
			t.Fatal("normalization is not idempotent")
		}
	})
}

func FuzzWorkflowValidation(f *testing.F) {
	f.Add([]byte{2, 1, 1, 0})
	f.Add([]byte{5, 0, 1, 3, 4})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		n := int(data[0]%8) + 1
		steps := make([]any, n)
		for i := 0; i < n; i++ {
			step := row{"id": fmt.Sprintf("step:s%d", i), "kind": "invoke"}
			if i+1 < len(data) && data[i+1]&1 != 0 {
				step["compensateWith"] = fmt.Sprintf("step:missing%d", i)
			}
			steps[i] = step
		}
		workflow := row{"steps": steps, "edges": []any{}}
		first := errorText(validateWorkflow(workflow))
		for i := 0; i < 8; i++ {
			if got := errorText(validateWorkflow(workflow)); got != first {
				t.Fatalf("workflow validation is nondeterministic: %q != %q", first, got)
			}
		}
	})
}

// Compare the validator's merged transaction states against an exhaustive
// path walk over a small acyclic workflow. Edge failures preserve input state.
func FuzzTransactionPaths(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3})
	f.Add([]byte{0, 1, 2 | 8, 3})
	f.Add([]byte{0 | 32, 1, 2, 3})
	f.Add([]byte{0, 1 | 16, 4})
	f.Fuzz(func(t *testing.T, encoded []byte) {
		if len(encoded) == 0 || len(encoded) > 10 {
			return
		}
		kinds := []string{"begin", "write", "commit", "publish", "rollback", "read", "enqueue", "invoke"}
		events := []string{"success", "failure", "timeout", "condition"}
		name := func(i int) string { return fmt.Sprintf("step:s%d", i) }
		steps, edges := []any{}, []any{}
		for i, code := range encoded {
			steps = append(steps, row{"id": name(i), "kind": kinds[code&7], "transaction": "payment"})
			add := func(dest int, event byte) {
				if dest < len(encoded) {
					edge := row{"from": name(i), "to": name(dest), "on": events[event]}
					if event == 3 {
						edge["condition"] = "declared guard"
					}
					edges = append(edges, edge)
				}
			}
			add(i+1, (code>>3)&3)
			if code&32 != 0 {
				add(i+2, code>>6)
			}
		}
		var walk func(int, string) bool
		walk = func(i int, initial string) bool {
			code := encoded[i]
			state := initial
			switch kinds[code&7] {
			case "begin":
				if initial == "active" {
					return false
				}
				state = "active"
			case "commit", "rollback":
				if initial != "active" {
					return false
				}
				state = kinds[code&7]
			case "write", "read", "enqueue":
				if initial != "active" {
					return false
				}
			case "publish":
				if initial != "commit" {
					return false
				}
			}
			if i+1 == len(encoded) {
				return state != "active"
			}
			visit := func(dest int, event byte) bool {
				if event == 1 || event == 2 {
					return walk(dest, initial)
				}
				return walk(dest, state)
			}
			if !visit(i+1, (code>>3)&3) {
				return false
			}
			return code&32 == 0 || i+2 >= len(encoded) || visit(i+2, code>>6)
		}
		want := walk(0, "initial")
		workflow := row{"steps": steps, "edges": edges, "complete": true, "evidence": "declared"}
		for range 2 {
			if err := validateWorkflow(workflow); (err == nil) != want {
				t.Fatalf("expected valid=%t for %x, got %v", want, encoded, err)
			}
			slices.Reverse(steps)
			slices.Reverse(edges)
		}
	})
}
