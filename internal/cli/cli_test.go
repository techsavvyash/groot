package cli

import "testing"

func TestParseNewLanguage(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want newOptions
	}{
		{name: "default Go", args: []string{"shipping"}, want: newOptions{name: "shipping", language: "go"}},
		{name: "explicit Go", args: []string{"--lang", "go", "shipping", "--module", "example.com/shipping"}, want: newOptions{name: "shipping", language: "go", module: "example.com/shipping"}},
		{name: "TypeScript before name", args: []string{"--lang", "typescript", "shipping"}, want: newOptions{name: "shipping", language: "typescript"}},
		{name: "TypeScript after name", args: []string{"--framework", "../groot", "shipping", "--lang=typescript"}, want: newOptions{name: "shipping", language: "typescript", framework: "../groot"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseNew(test.args)
			if err != nil || got != test.want {
				t.Fatalf("parseNew(%q) = %+v, %v, want %+v", test.args, got, err, test.want)
			}
		})
	}
}

func TestParseNewRejectsExtraArguments(t *testing.T) {
	if _, err := parseNew([]string{"shipping", "--lang", "typescript", "extra"}); err == nil {
		t.Fatal("parseNew accepted an extra positional argument")
	}
}

func TestParseConfigSupportsFlagsAroundArguments(t *testing.T) {
	got, err := parseConfig([]string{"--env", "production", "explain", "--json", "payments.max_amount"})
	if err != nil || got.command != "explain" || !got.asJSON || got.env != "production" ||
		len(got.args) != 1 || got.args[0] != "payments.max_amount" {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, args := range [][]string{
		{"list", "ignored"},
		{"explain"},
		{"diff", "development"},
		{"validate", "--env"},
		{"validate", "--env="},
		{"validate", "--env", "--json"},
	} {
		if _, err := parseConfig(args); err == nil {
			t.Errorf("parseConfig accepted %q", args)
		}
	}
}
