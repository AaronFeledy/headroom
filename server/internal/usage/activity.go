package usage

// History covers a single meter window. Each point is [Unix seconds, percent used].
type History struct {
	Start    int64        `json:"start"`
	End      int64        `json:"end"`
	Points   [][2]float64 `json:"points"`
	RunOutAt *int64       `json:"run_out_at"`
}

// Event contains only a decision. Clients choose the wording and delivery policy.
type Event struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Meter     string `json:"meter,omitempty"`
	Level     int    `json:"level,omitempty"`
	Boundary  int64  `json:"boundary,omitempty"`
	LeadHours int    `json:"lead_hours,omitempty"`
	Count     int64  `json:"count,omitempty"`
	Early     bool   `json:"early,omitempty"`
	Previous  int64  `json:"previous,omitempty"`
}
