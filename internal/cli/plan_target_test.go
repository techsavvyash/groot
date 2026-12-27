package cli

import (
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/planning"
)

func TestPlanTargetOverrides(t *testing.T) {
	base := planning.Application{Name: "books", Language: "go", Module: "example.com/books"}
	for _, tc := range []struct {
		args string
		want planning.Application
	}{
		{"--lang=typescript --project books-ts", planning.Application{Name: "books-ts", Language: "typescript"}},
		{"--project=books-go --lang go --module example.org/app", planning.Application{Name: "books-go", Language: "go", Module: "example.org/app"}},
		{"--lang go", base},
	} {
		s := planning.Spec{Application: &base}
		opts, err := parsePlanOptions(append([]string{"demo's app.yaml"}, strings.Fields(tc.args)...))
		if err != nil {
			t.Fatal(err)
		}
		if err := opts.selectTarget(&s); err != nil {
			t.Fatal(err)
		}
		if got := *s.Application; got != tc.want || base.Name != "books" || base.Module != "example.com/books" {
			t.Fatalf("effective target %+v, source %+v", got, base)
		}
		got := opts.applyCommand("abc")
		if !strings.HasPrefix(got, "groot apply 'demo'\\''s app.yaml' --lang "+tc.want.Language) || !strings.HasSuffix(got, "--expect abc") {
			t.Fatalf("unexpected apply command %s", got)
		}
	}
}

func TestPlanRejectsAmbiguousOrUnsafeTarget(t *testing.T) {
	for _, args := range []string{
		"--project", "--module=", "--lang --json", "--lang=go --lang typescript",
		"--project ../books", "--project " + strings.Repeat("p", 65), "--lang ts",
		"--lang typescript --module example.org/book", "--module ../oops",
	} {
		opts, err := parsePlanOptions(strings.Fields(args))
		if err == nil {
			err = opts.selectTarget(&planning.Spec{Application: &planning.Application{Name: "books", Language: "go"}})
		}
		if err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	opts, _ := parsePlanOptions([]string{"--project", "app"})
	if err := opts.selectTarget(&planning.Spec{}); err == nil {
		t.Fatal("accepted project overrides without an application")
	}
}
