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
	return p.Auth == resolver.ChatGPTAuth && strings.TrimRight(p.Endpoint, "/") == resolver.ChatGPTBackendURL &&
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
	if old := personalBinding(m.snapshot()); old != "" && old != current {
		return nil, personalChanged
	}
	return models, ""
}

func personalBinding(s saved) string {
	for _, grant := range s.Cloud {
		if grant.Personal {
			return s.Bindings[grant.Model.ID]
		}
	}
	return ""
}

func (m *Manager) personalModel(ref string) (resolver.ProviderConfig, error) {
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
	var device, pinned string
	old := m.snapshot()
	identity := personalBinding(old)
	for i := range s.Cloud {
		g := &s.Cloud[i]
		if !g.Personal {
			continue
		}
		if !g.Model.Cloud || len(g.Clients) != 1 || g.Clients[0].Monthly != 0 || !mesh.Identifier.MatchString(g.Clients[0].ID) ||
			device != "" && device != g.Clients[0].ID {
			return errors.New("для всех личных моделей ChatGPT укажите один ID своего ПК")
		}
		device = g.Clients[0].ID
		ref := g.Model.ID
		g.Model.InputPrice, g.Model.OutputPrice = 0, 0
		if bind {
			if identity == "" {
				identity = m.Registry.ChatGPTBinding()
			}
			if identity == "" {
				return errors.New(personalLogin)
			}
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
				if identity != m.Registry.ChatGPTBinding() {
					return errors.New(personalChanged)
				}
			}
			s.Bindings[ref] = identity
		}
		id := s.Bindings[ref]
		if !strings.HasPrefix(id, "personal:") || pinned != "" && pinned != id {
			return errors.New(personalChanged)
		}
		pinned = id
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
