package modelquery

import (
	"fmt"
	"maps"
	"slices"
)

// ProviderChoices resolves one set of explicit provider choices. Families sharing a
// selector must agree. Independent, unmentioned selectors remain dynamic.
func ProviderChoices(model Record, requested map[string]string) (map[string]string, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	families := map[string]Record{}
	for _, f := range Rows(model, "families") {
		families[Text(f, "id")] = f
	}
	byKey := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(requested)) {
		f, ok := families[id]
		if !ok {
			return nil, fmt.Errorf("unknown provider family %s", id)
		}
		key := Text(f, "selectorKey")
		if key == "" {
			return nil, fmt.Errorf("missing provider selector for %s", id)
		}
		if prior, seen := byKey[key]; seen && prior != requested[id] {
			return nil, fmt.Errorf("conflicting provider choices for selector %s", key)
		}
		byKey[key] = requested[id]
	}
	pins := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(families)) {
		f := families[id]
		choice, pinned := byKey[Text(f, "selectorKey")]
		if !pinned {
			continue
		}
		if choice == "" || !slices.ContainsFunc(Rows(f, "candidates"), func(c Record) bool { return Text(c, "name") == choice }) {
			return nil, fmt.Errorf("unknown candidate for %s", id)
		}
		pins[id] = choice
	}
	return pins, nil
}
