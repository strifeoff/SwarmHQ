package mesh

// Memory and disk are MiB. Missing measurements stay nil, including on
// older nodes. No host paths, device serial numbers or process lists.
type Resources struct {
	CPU      int    `json:"cpu"`
	Load     *int   `json:"load,omitempty"`
	RAM      int    `json:"ram"`
	Free     int    `json:"free"`
	Disk     int64  `json:"disk"`
	GPU      string `json:"gpu,omitempty"`
	VRAM     int    `json:"vram,omitempty"`
	VRAMFree int    `json:"vramFree,omitempty"`
	Util     *int   `json:"util,omitempty"`
	Temp     *int   `json:"temp,omitempty"`
	Watts    *int   `json:"watts,omitempty"`
}

func (r Resources) Valid() bool {
	valid := func(p *int, max int) bool { return p == nil || *p >= 0 && *p <= max }
	return r.CPU >= 0 && r.CPU <= 65536 && r.Free >= 0 && r.Free <= r.RAM && r.RAM <= 1<<26 && r.Disk >= 0 && len(r.GPU) <= 180 && r.VRAMFree >= 0 && r.VRAMFree <= r.VRAM && r.VRAM <= 1<<24 && valid(r.Load, 100) && valid(r.Util, 100) && valid(r.Temp, 250) && valid(r.Watts, 100000)
}
