package mesh

// PairRequest never carries a group, owner flag, or device identity chosen by a joining PC.
type PairRequest struct {
	Mode string `json:"mode,omitempty"`
	Code string `json:"code,omitempty"`
	Name string `json:"name,omitempty"`
	ID   string `json:"id,omitempty"`
}
type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Client bool   `json:"client"`
	Node   bool   `json:"node"`
	Paired bool   `json:"paired,omitempty"`
}
type PairState struct {
	ID      string   `json:"id"`
	Owner   bool     `json:"owner,omitempty"`
	Devices []Device `json:"devices,omitempty"`
	Code    string   `json:"code,omitempty"`
	Seconds int      `json:"seconds,omitempty"`
}
type PairKeys struct {
	ID     string `json:"id"`
	Client string `json:"client,omitempty"`
	Node   string `json:"node,omitempty"`
}

func PairMode(mode string) bool { return mode == "client" || mode == "node" || mode == "mixed" }
