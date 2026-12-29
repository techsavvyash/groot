package cli

import (
	"errors"
	"fmt"
	"strings"
)

type providerOptions struct {
	all      bool
	selected map[string]string
}

func parseTests(args []string) (providerOptions, error) { return parseProviders(args, true) }

func parseProviders(args []string, allowAll bool) (providerOptions, error) {
	options := providerOptions{selected: map[string]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--all-providers" {
			if !allowAll {
				return options, errors.New("--all-providers is for groot test. Use groot build for runtime selection or --provider FAMILY=CANDIDATE to pin a choice")
			}
			if options.all {
				return options, errors.New("provide --all-providers once")
			}
			options.all = true
			continue
		}
		var input string
		if arg == "--provider" {
			i++
			if i >= len(args) {
				return options, errors.New("--provider requires FAMILY=CANDIDATE")
			}
			input = args[i]
		} else if strings.HasPrefix(arg, "--provider=") {
			input = strings.TrimPrefix(arg, "--provider=")
		} else {
			return options, errors.New(usage)
		}
		id, candidate, ok := strings.Cut(input, "=")
		if !ok || id == "" || candidate == "" {
			return options, errors.New("--provider requires FAMILY=CANDIDATE")
		}
		if !strings.HasPrefix(id, "family:") {
			id = "family:" + id
		}
		if _, seen := options.selected[id]; seen {
			return options, fmt.Errorf("provider family %s specified twice", id)
		}
		options.selected[id] = candidate
	}
	if options.all && len(options.selected) > 0 {
		return options, errors.New("choose --all-providers or --provider")
	}
	return options, nil
}
