package groot

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/techsavvyash/groot/runtimes/go/fault"
)

func TestInvalidToolFieldsIncludeOverflowAndOtherInvalidNumbers(t *testing.T) {
	schema := &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{
		"quantity": {Type: "integer"}, "price": {Type: "integer"}, "units": {Type: "integer"},
	}, Required: []string{"quantity", "units"}}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	check := &toolInputValidator{root: resolved}
	for raw, want := range map[string][]string{
		`{"quantity":1e500,"units":1}`:                    {"quantity"},
		`{"quantity":1.00000000000000001,"price":1e-500}`: {"quantity", "price", "units"},
		`{"quantity":null,"units":"bad"}`:                 {"quantity", "units"},
	} {
		valid, issues := check.validate(json.RawMessage(raw))
		if valid || !reflect.DeepEqual(issues, fault.FieldIssues(want)) {
			t.Errorf("%s: got %v %v want %v", raw, valid, issues, want)
		}
	}
}
