package scaffold

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

func parseServiceArgs(args []string) ([]string, error) {
	var ports []string
	for len(args) > 0 {
		flag, value, inline := strings.Cut(args[0], "=")
		args = args[1:]
		if flag != "--requires" {
			return nil, fmt.Errorf("unsupported service option %q", flag)
		}
		if !inline {
			if len(args) == 0 || strings.HasPrefix(args[0], "--") {
				return nil, errors.New("--requires needs one or more outbound ports")
			}
			value, args = args[0], args[1:]
		}
		for entry := range strings.SplitSeq(value, ",") {
			name, err := selectedPort(entry)
			if err != nil {
				return nil, err
			}
			if slices.Contains(ports, name) {
				return nil, fmt.Errorf("duplicate outbound port %s", name)
			}
			ports = append(ports, name)
		}
	}
	return ports, nil
}

func serviceWithDependencies(name, outbound string, ports []string) (string, string) {
	var fields, initialization strings.Builder
	parameters := make([]string, 0, len(ports))
	fakes := make([]string, 0, len(ports))
	for index, port := range ports {
		field := fmt.Sprintf("dependency%d", index+1)
		typ := "outbound." + port
		fmt.Fprintf(&fields, "%s %s\n", field, typ)
		fmt.Fprintf(&initialization, "%s: %s,\n", field, field)
		parameters = append(parameters, field+" "+typ)
		// An embedded interface is a typed inert fake for the echo skeleton.
		fakes = append(fakes, "struct{"+typ+"}{}")
	}
	implementation := fmt.Sprintf(`package app

import (
    "context"
    outbound %q
)

type %s struct {
%s
}

func New%s(%s) *%s {
    return &%s{
%s
    }
}

func (*%s) Execute(ctx context.Context, value string) (string, error) {
    // Replace this echo with the business rule.
    return value, ctx.Err()
}
`, outbound, name, fields.String(), name, strings.Join(parameters, ", "), name, name, initialization.String(), name)
	test := fmt.Sprintf(`package app

import (
    "context"
    "testing"
    outbound %q
)

func Test%s(t *testing.T) {
    got, err := New%s(%s).Execute(context.Background(), "sample")
    if err != nil || got != "sample" {
        t.Fatalf("got %%q, %%v", got, err)
    }
}
`, outbound, name, name, strings.Join(fakes, ", "))
	return implementation, test
}
