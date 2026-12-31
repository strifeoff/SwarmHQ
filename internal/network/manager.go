// Package network embeds an opt-in model node and a network provider in the desktop app.
package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/orchestr"
	"agentum/internal/policy"
	"agentum/internal/providers"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
	"agentum/internal/providers/usage"
)

// DefaultGateway is an optional release preset. A fresh install is always offline.
var DefaultGateway string

type Config struct {
	ShareMetrics bool             `json:"shareMetrics,omitempty"`
	KeepRAM      int              `json:"keepRam,omitempty"`
	KeepVRAM     int              `json:"keepVram,omitempty"`
	MaxCPU       int              `json:"maxCpu,omitempty"`
	MaxTemp      int              `json:"maxTemp,omitempty"`
	Mode         string           `json:"mode"`
	URL          string           `json:"url"`
	ClientKey    string           `json:"clientKey,omitempty"`
	NodeKey      string           `json:"nodeKey,omitempty"`
	Device       string           `json:"device"`
	Limit        int              `json:"limit"`
	LocalFirst   bool             `json:"localFirst"`
	Paused       bool             `json:"paused"`
	Shares       []mesh.Model     `json:"shares"`
	Cloud        []CloudShare     `json:"cloud,omitempty"`
	Routing      orchestr.Routing `json:"routing"`
}

func (c Config) Client() bool  { return c.Mode == "client" || c.Mode == "mixed" }
func (c Config) Hosting() bool { return c.Mode == "node" || c.Mode == "mixed" }

type saved struct {
	PairedID string `json:"pairedId,omitempty"`
	Vault    string `json:"vault,omitempty"`
	Config
	Bindings map[string]string `json:"bindings"`
}
type State struct {
	PairedID        string       `json:"pairedId,omitempty"`
	ClaudeInstalled bool         `json:"claudeInstalled,omitempty"`
	PersonalModels  []mesh.Model `json:"personalModels,omitempty"`
	PersonalNote    string       `json:"personalNote,omitempty"`
	CloudModels     []mesh.Model `json:"cloudModels,omitempty"`
	CloudNotes      []string     `json:"cloudNotes,omitempty"`
	CloudUsage      []CloudUsage `json:"cloudUsage,omitempty"`
	Month           string       `json:"month"`
	Config          Config       `json:"config"`
	HasClient       bool         `json:"hasClient"`
	HasNode         bool         `json:"hasNode"`
	Status          string       `json:"status"`
	Error           string       `json:"error,omitempty"`
	Self            mesh.Node    `json:"self"`
	Nodes           []mesh.Node  `json:"nodes"`
	ClientError     string       `json:"clientError,omitempty"`
}
type Manager struct {
	claude         *claudeCLI
	cloudTransport http.RoundTripper
	*providers.Registry
	file               string
	settings           *resolver.Settings
	key                func(string) string
	life               sync.Mutex
	mu                 sync.RWMutex
	conf               saved
	status, diagnostic string
	self               mesh.Node
	remote             *usage.Middleware
	windows            map[string]int
	lifetime           context.Context
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
	local              atomic.Int32
}

func New(dir string, s *resolver.Settings, r *providers.Registry, key func(string) string) *Manager {
	m := &Manager{file: filepath.Join(dir, "network.json"), settings: s, Registry: r, key: key}
	m.claude = findClaude()
	hostname, _ := os.Hostname()
	m.conf.Config = Config{Mode: "local", URL: DefaultGateway, Device: hostname, Limit: 1, LocalFirst: true, Routing: orchestr.Routing{AutoNode: true, AutoModel: true, Parallel: true, Max: 4, Reassign: true, Preference: "баланс"}}
	m.status = "Локальный режим"
	var cfg saved
	data, err := os.ReadFile(m.file)
	if errors.Is(err, os.ErrNotExist) {
		return m
	}
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		m.diagnostic = "Не удалось прочитать network.json. Сеть отключена"
		return m
	}
	if cfg.Vault != "" || cfg.PairedID != "" {
		if err = restorePair(&cfg); err != nil {
			m.diagnostic = err.Error()
			cfg.Mode = "local"
			cfg.ClientKey = ""
			cfg.NodeKey = ""
			m.conf = cfg
			return m
		}
	}
	if err = m.validate(&cfg, false); err != nil {
		m.diagnostic = err.Error()
		cfg.Mode = "local"
		m.conf = cfg
		return m
	}
	m.start(cfg)
	return m
}
func (m *Manager) snapshot() saved { m.mu.RLock(); defer m.mu.RUnlock(); return m.conf }
func (m *Manager) Rules() orchestr.Routing {
	cfg := m.snapshot()
	rules := cfg.Routing
	rules.Enabled = rules.Enabled && cfg.Client()
	return rules
}
func (m *Manager) LocalModels() []string {
	var models []string
	for _, p := range m.settings.Providers() {
		if !localProvider(p) || p.Name == "Network" {
			continue
		}
		for _, id := range p.Models {
			models = append(models, p.Name+"/"+id)
		}
	}
	return models
}
func loopback(host string) bool { return host == "localhost" || net.ParseIP(host).IsLoopback() }
func localProvider(p resolver.ProviderConfig) bool {
	u, err := url.Parse(p.Endpoint)
	return err == nil && p.Auth == "" && u.User == nil && loopback(u.Hostname()) && (u.Scheme == "http" || u.Scheme == "https") && !strings.Contains(p.Name, "/") && (strings.TrimRight(u.Path, "/") == "" || strings.TrimRight(u.Path, "/") == "/v1")
}
func (m *Manager) source(ref string) (resolver.ProviderConfig, error) {
	b, err := m.settings.Resolve(ref)
	if err != nil || b.Provider.Name+"/"+b.Model != ref || !localProvider(b.Provider) || b.Provider.Name == "Network" {
		return resolver.ProviderConfig{}, fmt.Errorf("можно передавать только модели локального API на этом ПК (%s)", ref)
	}
	return b.Provider, nil
}
func (m *Manager) localClient(p resolver.ProviderConfig) (*openai.Client, error) {
	return openai.New(openai.Config{Endpoint: p.Endpoint, APIKeyEnv: p.APIKeyEnv, APIKeyFunc: func() string {
		if m.key != nil {
			return m.key(p.Name)
		}
		return ""
	}})
}
func (m *Manager) Discover(ctx context.Context) ([]mesh.Model, []string) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var out []mesh.Model
	var notes []string
	for _, p := range m.settings.Providers() {
		if !localProvider(p) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cl, err := m.localClient(p)
			var models []string
			if err == nil {
				models, err = cl.Models(ctx)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				notes = append(notes, p.Name+": проверьте адрес, ключ и запуск сервера")
				return
			}
			if len(models) == 0 {
				notes = append(notes, p.Name+": сервер доступен, список моделей пуст. Загрузите модель на сервере и повторите поиск")
			}
			for _, id := range models {
				out = append(out, mesh.Model{ID: p.Name + "/" + id, Context: cl.ContextSize(id), InputPrice: p.Pricing.InputPer1M, OutputPrice: p.Pricing.OutputPer1M})
			}
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, notes
}

func (m *Manager) validate(s *saved, bind bool) error {
	if err := m.validatePersonal(s, bind); err != nil {
		return err
	}
	if s.KeepRAM < 0 || s.KeepRAM > 1<<24 || s.KeepVRAM < 0 || s.KeepVRAM > 1<<22 || s.MaxCPU < 0 || s.MaxCPU > 100 || s.MaxTemp < 0 || s.MaxTemp > 110 {
		return errors.New("недопустимые ограничения узла")
	}
	if s.Mode == "local" {
		return nil
	}
	if !s.Hosting() && !s.Client() {
		return errors.New("неизвестный режим сети")
	}
	if !gatewayURL(s.URL) {
		return errors.New("укажите HTTPS-адрес Gateway без /v1. HTTP допускается только для локального теста")
	}
	if s.Client() && s.ClientKey == "" || s.Hosting() && s.NodeKey == "" {
		return errors.New("нужен ключ для каждого включённого режима")
	}
	if s.Client() && s.Hosting() && s.ClientKey == s.NodeKey {
		return errors.New("используйте разные ключи узла и клиента")
	}
	// Refuse misplaced provider credentials before Test or Save contacts a remote host.
	if s.Hosting() && !strings.HasPrefix(s.NodeKey, "ag_node_") {
		return errors.New("в поле узла нужен ключ Gateway с префиксом ag_node_. Ключ Strata вводится только в настройках провайдера")
	}
	if s.Client() && !strings.HasPrefix(s.ClientKey, "ag_client_") {
		return errors.New("для клиента нужен ключ Gateway с префиксом ag_client_. Выдайте отдельный ключ для этого ПК")
	}
	if s.Routing.Max < 1 || s.Routing.Max > 16 {
		return errors.New("допустимо от 1 до 16 параллельных задач")
	}
	switch s.Routing.Preference {
	case "баланс", "скорость", "качество", "стоимость":
	default:
		return errors.New("неизвестный приоритет")
	}
	if !s.Hosting() {
		return nil
	}
	// Removing the last grant must revoke access even on a cloud-only node.
	models := append([]mesh.Model(nil), s.Shares...)
	for _, model := range s.Shares {
		if model.Cloud {
			return errors.New("для облачной модели задайте доступ клиентов")
		}
		p, err := m.source(model.ID)
		if err != nil {
			return err
		}
		if bind {
			s.Bindings[model.ID] = p.Endpoint
		}
		if s.Bindings[model.ID] != p.Endpoint {
			return errors.New("адрес провайдера изменился. Подтвердите модели заново")
		}
	}
	if err := m.validateCloud(s, bind); err != nil {
		return err
	}
	for _, share := range s.Cloud {
		models = append(models, share.Model)
	}
	return (mesh.Node{Name: s.Device, Limit: s.Limit, Models: models}).Validate()
}
func (m *Manager) prepare(c Config) (saved, error) {
	old := m.snapshot()
	c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
	c.Device = strings.TrimSpace(c.Device)
	c.ClientKey = strings.TrimSpace(c.ClientKey)
	c.NodeKey = strings.TrimSpace(c.NodeKey)
	if old.URL == c.URL {
		if c.ClientKey == "" {
			c.ClientKey = old.ClientKey
		}
		if c.NodeKey == "" {
			c.NodeKey = old.NodeKey
		}
	}
	if len(old.Cloud) > 0 && len(c.Cloud) > 0 && (c.URL != old.URL || c.NodeKey != old.NodeKey) {
		return saved{}, errors.New("перед сменой сервера или ключа узла снимите доступ ко всем облачным моделям и примените изменения")
	}
	// Validation fills provider metadata. Never mutate a live worker's shares.
	c.Cloud = append([]CloudShare(nil), c.Cloud...)
	if old.PairedID != "" && (old.URL != c.URL || old.NodeKey != c.NodeKey || old.ClientKey != c.ClientKey) {
		return saved{}, errors.New("для смены сети используйте новый код подключения")
	}
	cfg := saved{Config: c, Bindings: map[string]string{}, PairedID: old.PairedID, Vault: old.Vault}
	return cfg, m.validate(&cfg, true)
}
func (m *Manager) Test(ctx context.Context, c Config) error {
	s, err := m.prepare(c)
	if err != nil {
		return err
	}
	if s.Client() {
		if _, err = nodes(ctx, s.Config); err != nil {
			return err
		}
	}
	if s.Hosting() {
		var ack mesh.Ack
		if _, err = call(ctx, s.URL, s.NodeKey, "", "/api/node/check", nil, &ack); err != nil {
			return err
		}
		if len(s.Cloud) > 0 && !ack.CloudAccess {
			return errors.New(updateGateway)
		}
		if len(s.Shares) == 0 {
			return nil
		}
		items, _ := m.Discover(ctx)
		for _, share := range s.Shares {
			found := false
			for _, model := range items {
				if model.ID == share.ID {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%s не найдена на локальном сервере", share.ID)
			}
		}
	}
	return nil
}
func (m *Manager) Save(c Config) error {
	m.life.Lock()
	defer m.life.Unlock()
	cfg, err := m.prepare(c)
	if err != nil {
		return err
	}
	return m.persist(cfg)
}
func (m *Manager) persist(cfg saved) error {
	disk := cfg
	if disk.Vault != "" {
		disk.ClientKey = ""
		disk.NodeKey = ""
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.file)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".network-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	e := tmp.Close()
	if err != nil {
		return err
	}
	if e != nil {
		return e
	}
	if err = os.Rename(tmp.Name(), m.file); err != nil {
		return err
	}
	m.stop()
	m.start(cfg)
	return nil
}
func (m *Manager) stop() {
	if m.cancel != nil {
		m.cancel()
		m.wg.Wait()
		m.cancel = nil
	}
}
func (m *Manager) Close() { m.life.Lock(); defer m.life.Unlock(); m.stop() }
func (m *Manager) start(cfg saved) {
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.mu.Lock()
	m.conf = cfg
	m.lifetime = ctx
	m.self = mesh.Node{}
	m.status = "Локальный режим"
	m.diagnostic = ""
	m.remote = nil
	m.windows = nil
	if cfg.Client() {
		m.status = "Клиент"
		cl, err := openai.New(openai.Config{Endpoint: cfg.URL + "/v1", APIKeyFunc: func() string { return cfg.ClientKey }})
		if err == nil {
			m.remote = usage.New(cl, m.Tracker(), "Network")
		} else {
			m.diagnostic = err.Error()
		}
	}
	if cfg.Hosting() {
		m.status = "Подключение…"
		m.wg.Add(1)
		go func() { defer m.wg.Done(); m.run(ctx, cfg.Config) }()
	}
	m.mu.Unlock()
}
func (m *Manager) View(ctx context.Context) State {
	m.mu.RLock()
	c := m.conf.Config
	state := State{PairedID: m.conf.PairedID, Config: c, Self: m.self, Status: m.status, Error: m.diagnostic, HasClient: c.ClientKey != "", HasNode: c.NodeKey != ""}
	m.mu.RUnlock()
	state.Config.ClientKey = ""
	state.Config.NodeKey = ""
	state.CloudModels, state.CloudNotes = m.cloudModels()
	state.PersonalModels, state.PersonalNote = m.personalModels()
	state.ClaudeInstalled = m.claude != nil
	if state.ClaudeInstalled {
		for _, model := range claudeAliases {
			state.PersonalModels = append(state.PersonalModels, mesh.Model{ID: claudePrefix + model, Cloud: true, Tools: true})
		}
	}
	state.Month = monthUTC()
	if rows, err := m.readUsage(state.Month); err == nil {
		state.CloudUsage = rows
	} else {
		state.CloudNotes = append(state.CloudNotes, accountError)
	}
	if c.Client() {
		ns, err := m.catalog(ctx, c)
		if err != nil {
			state.ClientError = err.Error()
		} else {
			state.Nodes = ns
		}
	}
	return state
}
func (m *Manager) Nodes(ctx context.Context) ([]mesh.Node, error) {
	cfg := m.snapshot()
	if !cfg.Client() {
		return nil, errors.New("сетевой клиент выключен")
	}
	return m.catalog(ctx, cfg.Config)
}

// A destination chosen on demand may have no persistent role card,
// so the ordinary model health check will not have asked for it.
func (m *Manager) catalog(ctx context.Context, c Config) ([]mesh.Node, error) {
	ns, err := nodes(ctx, c)
	if err != nil {
		return nil, err
	}
	windows := make(map[string]int)
	for _, n := range ns {
		if !n.Online || n.Paused {
			continue
		}
		for _, model := range n.Models {
			if model.Context >= 1024 {
				windows[n.ID+"/"+model.ID] = model.Context
			}
		}
	}
	m.mu.Lock()
	if m.conf.URL == c.URL && m.conf.ClientKey == c.ClientKey && m.conf.Client() {
		m.windows = windows
	}
	m.mu.Unlock()
	return ns, nil
}

// The reserved Network prefix fails closed even when the network is off.
// It must never be treated as an unknown model on the default provider.
func (m *Manager) Resolve(ref string) (core.Provider, string, error) {
	if id, ok := strings.CutPrefix(ref, mesh.Prefix); ok {
		return remoteProvider{m}, id, nil
	}
	return m.Registry.Resolve(ref)
}

type remoteProvider struct{ *Manager }

func (r remoteProvider) ContextSize(id string) int {
	r.mu.RLock()
	remote, size := r.remote, r.windows[id]
	r.mu.RUnlock()
	if size > 0 {
		return size
	}
	if remote != nil {
		return remote.ContextSize(id)
	}
	return 0
}

func (r remoteProvider) Chat(ctx context.Context, id string, msgs []core.Message) (string, error) {
	var acc core.Accumulator
	if err := r.ChatStream(ctx, id, msgs, nil, acc.Add); err != nil {
		return "", err
	}
	result, err := acc.Message()
	return result.Content, err
}
func (r remoteProvider) ChatStream(ctx context.Context, id string, msgs []core.Message, tools []core.ToolSpec, emit func(core.StreamEvent) error) error {
	return r.Manager.ChatStreamUsage(ctx, mesh.Prefix+id, msgs, tools, emit, nil)
}
func (r remoteProvider) ChatStreamUsage(ctx context.Context, id string, msgs []core.Message, tools []core.ToolSpec, emit func(core.StreamEvent) error, usageFn func(openai.Usage)) error {
	return r.Manager.ChatStreamUsage(ctx, mesh.Prefix+id, msgs, tools, emit, usageFn)
}
func (m *Manager) ProviderFor(ref string) (policy.ProviderInfo, error) {
	if strings.HasPrefix(ref, mesh.Prefix) {
		return policy.ProviderInfo{Name: "Network", Endpoint: m.snapshot().URL}, nil
	}
	return m.Registry.ProviderFor(ref)
}
func (m *Manager) Models(ctx context.Context) ([]string, error) {
	m.mu.RLock()
	remote := m.remote
	m.mu.RUnlock()
	if remote == nil {
		return nil, errors.New("сетевой клиент выключен")
	}
	return remote.Models(ctx)
}

// Do not let the embedded registry interpret Network/... as a model name
// on the default provider on the non-usage paths.
func (m *Manager) Chat(ctx context.Context, ref string, msgs []core.Message) (string, error) {
	var acc core.Accumulator
	if err := m.ChatStream(ctx, ref, msgs, nil, acc.Add); err != nil {
		return "", err
	}
	msg, err := acc.Message()
	return msg.Content, err
}
func (m *Manager) ChatStream(ctx context.Context, ref string, msgs []core.Message, tools []core.ToolSpec, emit func(core.StreamEvent) error) error {
	return m.ChatStreamUsage(ctx, ref, msgs, tools, emit, nil)
}
func (m *Manager) ChatStreamUsage(ctx context.Context, ref string, msgs []core.Message, tools []core.ToolSpec, emit func(core.StreamEvent) error, usageFn func(openai.Usage)) error {
	if id, ok := strings.CutPrefix(ref, mesh.Prefix); ok {
		m.mu.RLock()
		remote, lifetime := m.remote, m.lifetime
		m.mu.RUnlock()
		if remote == nil {
			return errors.New("сетевой клиент выключен")
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		return remote.ChatStreamUsage(ctx, id, msgs, tools, emit, usageFn)
	}
	m.local.Add(1)
	defer m.local.Add(-1)
	return m.Registry.ChatStreamUsage(ctx, ref, msgs, tools, emit, usageFn)
}
