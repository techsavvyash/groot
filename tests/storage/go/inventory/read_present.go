package inventory

import (
	"fmt"
	"slices"
)

type PresentedRead struct {
	Outcome string   `json:"outcome"`
	Mode    string   `json:"mode,omitempty"`
	Data    []Fact   `json:"data,omitzero"`
	Screen  []Screen `json:"screen,omitzero"`
	Tool    []Tool   `json:"tool,omitzero"`
}

type Screen struct {
	Label   string `json:"label"`
	Version int64  `json:"version"`
	Reserve bool   `json:"reserve"`
}

type Tool struct {
	SKU       string `json:"sku"`
	Available int64  `json:"available"`
	Version   int64  `json:"version"`
	Reserve   bool   `json:"reserve"`
}

// PresentRead formats one already authorized page without further I/O.
func PresentRead(read ReadOutcome) PresentedRead {
	output := PresentedRead{Outcome: read.Outcome, Mode: read.Mode}
	if read.Outcome != "ok" {
		return output
	}
	output.Data = read.Facts
	output.Screen = make([]Screen, 0, len(read.Facts))
	output.Tool = make([]Tool, 0, len(read.Facts))
	for _, fact := range read.Facts {
		reserve := slices.Contains(fact.Actions, "reserve")
		output.Screen = append(output.Screen, Screen{fmt.Sprintf("%s · %d available", fact.SKU, fact.Available), fact.Version, reserve})
		output.Tool = append(output.Tool, Tool{fact.SKU, fact.Available, fact.Version, reserve})
	}
	return output
}
