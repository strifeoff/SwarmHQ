package network

import (
	"context"
	"runtime"
	"sync"
	"time"

	"agentum/internal/mesh"
	"agentum/internal/providers/resolver"
)

func (m *Manager) Configured() []resolver.ProviderConfig { return m.settings.Providers() }
func (m *Manager) Mode() Config                          { c := m.snapshot().Config; c.ClientKey = ""; c.NodeKey = ""; return c }
func (c Config) hasLimits() bool {
	return c.KeepRAM > 0 || c.KeepVRAM > 0 || c.MaxCPU > 0 || c.MaxTemp > 0
}
func (c Config) permits(v *mesh.Resources) bool {
	if !c.hasLimits() {
		return true
	}
	return v != nil && v.Free >= c.KeepRAM && v.VRAMFree >= c.KeepVRAM && (c.MaxCPU == 0 || v.Load != nil && *v.Load <= c.MaxCPU) && (c.MaxTemp == 0 || v.Temp != nil && *v.Temp <= c.MaxTemp)
}
func (c Config) AllowsWork(v *mesh.Resources) bool { return c.permits(v) }

var readings struct {
	sync.Mutex
	at    time.Time
	value mesh.Resources
}
var measure = func(context.Context, *mesh.Resources) {}

func ReadResources(ctx context.Context) *mesh.Resources {
	readings.Lock()
	defer readings.Unlock()
	if time.Since(readings.at) > 3*time.Second {
		v := mesh.Resources{CPU: runtime.NumCPU()}
		measure(ctx, &v)
		readings.value = v
		readings.at = time.Now()
	}
	v := readings.value
	return &v
}
