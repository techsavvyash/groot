package fault

// PublicContract describes a catalog entry visible to clients.
type PublicContract struct {
	Code    string  `json:"code"`
	Kind    Kind    `json:"kind"`
	Message string  `json:"message"`
	Status  int     `json:"status"`
	Details Details `json:"details,omitempty"`
}

// OperationContract associates declared public codes with a native HTTP or MCP operation.
type OperationContract struct {
	OperationID     string
	Method          string
	Path            string
	Tool            string
	ToolOperationID string `json:",omitempty"`
	Errors          []PublicContract
}
