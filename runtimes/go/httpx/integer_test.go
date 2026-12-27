package httpx

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestJSONInt64AcceptsExactIntegers(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int64
	}{
		{"12", 12}, {"12.000", 12}, {"1.2e1", 12}, {"-1.2E+01", -12},
		{"100e-2", 1}, {"0.001e3", 1}, {"1.2000e+02", 120},
		{"9007199254740993.0", 9007199254740993},
		{"9223372036854775807.0", math.MaxInt64},
		{"-92233720368547758080e-1", math.MinInt64},
		{"0.0e" + strings.Repeat("9", 4096), 0},
		{"1.2e+" + strings.Repeat("0", 4096) + "1", 12},
		{"1" + strings.Repeat("0", 4096) + "e-4096", 1},
	} {
		var got JSONInt64
		if err := json.Unmarshal([]byte(tc.input), &got); err != nil || int64(got) != tc.want {
			t.Errorf("%.60s: got %d, %v; want %d", tc.input, got, err, tc.want)
		}
	}
}

func TestJSONInt64RejectsRoundingAndOverflow(t *testing.T) {
	for _, input := range []string{
		"1.1", "12.0000000000000000001", "9007199254740993.0000000001",
		"0.9999999999999999999999", "1e-9999", "1e9999", "1e+" + strings.Repeat("9", 4096),
		"9223372036854775808.0", "-9223372036854775809", "9223372036854775807.00000001",
		`"12"`, "true", "null", "[]", "{}", "+12", "012", "12 13",
	} {
		got := JSONInt64(99)
		if err := json.Unmarshal([]byte(input), &got); err == nil || got != 99 {
			t.Errorf("%.60s: got %d, %v; expected unchanged value and error", input, got, err)
		}
	}
}

func TestJSONInt64DecodesOnlyAnnotatedFields(t *testing.T) {
	var input struct {
		Count  JSONInt64
		Text   string
		Raw    json.RawMessage
		Custom rawNumber
		Any    any
	}
	body := `{"Count":1.2e1,"Text":"1.2e1","Raw":1.2e1,"Custom":1.2e1,"Any":1.2e1}`
	if err := json.Unmarshal([]byte(body), &input); err != nil {
		t.Fatal(err)
	}
	if input.Count != 12 || input.Text != "1.2e1" || string(input.Raw) != "1.2e1" || input.Custom != "1.2e1" || input.Any != float64(12) {
		t.Fatalf("other fields changed: %+v", input)
	}
}

type rawNumber string

func (r *rawNumber) UnmarshalJSON(data []byte) error {
	*r = rawNumber(data)
	return nil
}
