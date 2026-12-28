package network

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/providers/chatgpt"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
)

const personalLogin = "Войдите в ChatGPT на этом ПК в настройках провайдера."
const personalChanged = "Аккаунт ChatGPT изменился. Отключите личный доступ, примените изменения и выберите модели заново."

func personalProvider(p resolver.ProviderConfig) bool {
	return p.Name != "ClaudeCode" && p.Auth == resolver.ChatGPTAuth && strings.TrimRight(p.Endpoint, "/") == resolver.ChatGPTBackendURL &&
		!p.IsLocal() && !strings.EqualFold(p.Name, "Network") && !strings.Contains(p.Name, "/")
}

func (m *Manager) personalModels() ([]mesh.Model, string) {
	var models []mesh.Model
	for _, p := range m.settings.Providers() {
		if !personalProvider(p) {
			continue
		}
		for _, id := range p.Models {
			if id != "" {
				models = append(models, mesh.Model{ID: p.Name + "/" + id, Cloud: true, Tools: true})
			}
		}
	}
	if len(models) == 0 {
		return nil, "Добавьте провайдера «ChatGPT (подписка)» со стандартным адресом и выберите модели. Затем перезапустите Agentum."
	}
	current := m.Registry.ChatGPTBinding()
	if current == "" {
		return nil, personalLogin
	}
	if old := personalBinding(m.snapshot(), false); old != "" && old != current {
		return nil, personalChanged
	}
	return models, ""
}

func personalBinding(s saved, claude bool) string {
	for _, grant := range s.Cloud {
		if grant.Personal && strings.HasPrefix(grant.Model.ID, claudePrefix) == claude {
			return s.Bindings[grant.Model.ID]
		}
	}
	return ""
}

func (m *Manager) personalModel(ref string) (resolver.ProviderConfig, error) {
	if model, ok := strings.CutPrefix(ref, claudePrefix); ok {
		if !slices.Contains(claudeAliases, model) || m.claude == nil {
			return resolver.ProviderConfig{}, errors.New(claudeLogin)
		}
		return resolver.ProviderConfig{Name: "ClaudeCode", Auth: "claude-code", Endpoint: "https://claude.ai"}, nil
	}
	b, err := m.settings.Resolve(ref)
	if err != nil || !personalProvider(b.Provider) || b.Model == "" || ref != b.Provider.Name+"/"+b.Model || !slices.Contains(b.Provider.Models, b.Model) {
		return resolver.ProviderConfig{}, errors.New("выберите модель из списка личного провайдера ChatGPT")
	}
	b.Provider.Pricing = resolver.Pricing{}
	return b.Provider, nil
}

// Preserve the original sign-in on autosave and mode switches. A logout or
// account change suspends only these offers, leaving local/API models online.
func (m *Manager) validatePersonal(s *saved, bind bool) error {
	var device string
	pinned := map[bool]string{}
	old := m.snapshot()
	var cliID string
	for i := range s.Cloud {
		g := &s.Cloud[i]
		if !g.Personal {
			continue
		}
		if !g.Model.Cloud || len(g.Clients) != 1 || g.Clients[0].Monthly != 0 || !mesh.Identifier.MatchString(g.Clients[0].ID) ||
			device != "" && device != g.Clients[0].ID {
			return errors.New("для всех личных моделей укажите один ID своего ПК")
		}
		device = g.Clients[0].ID
		ref := g.Model.ID
		cli := strings.HasPrefix(ref, claudePrefix)
		prefix, changed := "personal:", personalChanged
		if cli {
			prefix, changed = "claude:", claudeChanged
			if !slices.Contains(claudeAliases, strings.TrimPrefix(ref, claudePrefix)) || g.Model.Vision {
				return errors.New("Claude Code поддерживает sonnet, opus и haiku без изображений")
			}
		}
		g.Model.InputPrice, g.Model.OutputPrice = 0, 0
		if bind {
			identity := personalBinding(old, cli)
			unchanged := old.Bindings[ref] == identity && slices.ContainsFunc(old.Cloud, func(prev CloudShare) bool {
				return prev.Personal && prev.Model.ID == ref && len(prev.Clients) == 1 && prev.Clients[0].ID == device
			})
			if !unchanged {
				if !s.Hosting() {
					return errors.New("включите режим узла для личного доступа")
				}
				if _, err := m.personalModel(ref); err != nil {
					return err
				}
				var current string
				if cli {
					if cliID == "" {
						cliID = m.claude.binding(context.Background(), true)
					}
					current = cliID
					if current == "" {
						return errors.New(claudeLogin)
					}
				} else {
					current = m.Registry.ChatGPTBinding()
					if current == "" {
						return errors.New(personalLogin)
					}
				}
				if identity != "" && identity != current {
					return errors.New(changed)
				}
				identity = current
			}
			s.Bindings[ref] = identity
		}
		id := s.Bindings[ref]
		if !strings.HasPrefix(id, prefix) || pinned[cli] != "" && pinned[cli] != id {
			return errors.New(changed)
		}
		pinned[cli] = id
	}
	return nil
}

type personalClient struct{ *chatgpt.Client }

func (c personalClient) Generate(ctx context.Context, model string, msgs []core.Message, tools []core.ToolSpec, _ openai.Sampling, emit func(core.StreamEvent) error, usage func(openai.Usage)) error {
	return c.ChatStreamUsage(ctx, model, msgs, tools, emit, usage)
}

var personalHTTP = &http.Client{
	Transport:     &http.Transport{IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (m *Manager) personalSource(ref string) (resolver.ProviderConfig, generator, error) {
	p, err := m.personalModel(ref)
	if err != nil {
		return p, nil, err
	}
	if p.Auth == "claude-code" {
		pin := m.snapshot().Bindings[ref]
		if pin == "" || m.claude.binding(context.Background(), false) != pin {
			return p, nil, errors.New(claudeLogin)
		}
		return p, claudeSession{m.claude, pin}, nil
	}
	stream := personalHTTP
	if m.cloudTransport != nil {
		stream = &http.Client{Transport: m.cloudTransport, CheckRedirect: personalHTTP.CheckRedirect}
	}
	client, err := m.Registry.PersonalChatGPT(m.snapshot().Bindings[ref], stream)
	if err != nil {
		return p, nil, err
	}
	return p, personalClient{client}, nil
}
