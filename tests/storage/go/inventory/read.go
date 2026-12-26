package inventory

import "context"

// ReadPort returns one ordered page from the requested read model. The
// application supplies workspace scope only after trusted authorization.
type ReadPort interface {
	List(context.Context, string, Criteria) ([]Stock, error)
}

type Criteria struct {
	Mode   string `json:"mode"`
	Prefix string `json:"prefix"`
	After  string `json:"after"`
	Limit  int    `json:"limit"`
}

type ReadRequest struct {
	Workspace  string   `json:"workspace"`
	Actor      string   `json:"actor"`
	Authorized bool     `json:"authorized"`
	CanReserve bool     `json:"canReserve"`
	Query      Criteria `json:"query"`
}

type ReadOutcome struct {
	Outcome string
	Mode    string
	Facts   []Fact
}

type Fact struct {
	SKU       string   `json:"sku"`
	Available int64    `json:"available"`
	Version   int64    `json:"version"`
	Actions   []string `json:"actions"`
}

func Read(ctx context.Context, port ReadPort, request ReadRequest) ReadOutcome {
	if !request.Authorized {
		return ReadOutcome{Outcome: "forbidden"}
	}
	query := request.Query
	if !identifier.MatchString(request.Actor) || !identifier.MatchString(request.Workspace) ||
		(query.Mode != "strong" && query.Mode != "projected") || query.Limit < 1 || query.Limit > 100 ||
		query.Prefix != "" && !identifier.MatchString(query.Prefix) || query.After != "" && !identifier.MatchString(query.After) {
		return ReadOutcome{Outcome: "invalid"}
	}
	rows, err := port.List(ctx, request.Workspace, query)
	if err != nil {
		return ReadOutcome{Outcome: "unavailable"}
	}
	facts := make([]Fact, 0, len(rows))
	for _, row := range rows {
		reserve := request.CanReserve && row.Available > 0
		actions := []string{}
		if reserve {
			actions = append(actions, "reserve")
		}
		facts = append(facts, Fact{row.SKU, row.Available, row.Version, actions})
	}
	return ReadOutcome{Outcome: "ok", Mode: query.Mode, Facts: facts}
}
