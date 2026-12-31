package network

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/policy"
	"agentum/internal/providers/anthropic"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
)

const updateGateway = "Для облачных моделей обновите Gateway на VPS. Доступ к облаку закрыт."

// The node owns both the ACL and the budget. The gateway only needs client IDs.
type CloudShare struct {
	Personal bool       `json:"personal,omitempty"`
	Model    mesh.Model `json:"model"`
	Clients  []Grant    `json:"clients"`
}
type Grant struct {
	ID      string `json:"id"`
	Monthly int64  `json:"monthly"`
}

func (s CloudShare) grant(id string) (Grant, bool) {
	for _, g := range s.Clients {
		if g.ID == id && mesh.Identifier.MatchString(id) {
			return g, true
		}
	}
	return Grant{}, false
}

// Multi-client grants are only for explicitly named API models.
func cloudProvider(p resolver.ProviderConfig) bool {
	u, err := url.Parse(p.Endpoint)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		!strings.ContainsAny(p.Endpoint, "?#") && !p.IsLocal() && !policy.IsLocalEndpoint(p.Endpoint) &&
		!strings.EqualFold(p.Name, "Network") && !strings.Contains(p.Name, "/") &&
		(p.Auth == "" || p.Auth == resolver.AnthropicAuth)
}

func (m *Manager) cloudKey(p resolver.ProviderConfig) string {
	k := strings.TrimSpace(os.Getenv(strings.TrimSpace(p.APIKeyEnv)))
	if k == "" && m.key != nil {
		k = strings.TrimSpace(m.key(p.Name))
	}
	if strings.HasPrefix(k, "ag_client_") || strings.HasPrefix(k, "ag_node_") {
		return ""
	}
	return k
}

func (m *Manager) cloudModels() (models []mesh.Model, notes []string) {
	for _, p := range m.settings.Providers() {
		if !cloudProvider(p) {
			if p.Auth == resolver.ChatGPTAuth {
				continue
			} else if p.Auth == resolver.QwenAuth {
				notes = append(notes, p.Name+" · вход по подписке доступен только владельцу. Для сети добавьте провайдера с API-ключом.")
			} else if !localProvider(p) {
				notes = append(notes, p.Name+" · для облака нужен внешний HTTPS API.")
			}
			continue
		}
		if m.cloudKey(p) == "" {
			notes = append(notes, p.Name+" · нужен API-ключ на этом ПК")
			continue
		}
		if len(p.Models) == 0 {
			notes = append(notes, p.Name+" · добавьте модели в настройках провайдера")
		}
		for _, id := range p.Models {
			if id != "" {
				models = append(models, mesh.Model{ID: p.Name + "/" + id, Cloud: true, InputPrice: p.Pricing.InputPer1M, OutputPrice: p.Pricing.OutputPer1M})
			}
		}
	}
	return
}

func (m *Manager) cloudSource(ref string) (resolver.ProviderConfig, error) {
	b, err := m.settings.Resolve(ref)
	if err != nil || b.Provider.Name+"/"+b.Model != ref || !cloudProvider(b.Provider) || !slices.Contains(b.Provider.Models, b.Model) || m.cloudKey(b.Provider) == "" {
		return resolver.ProviderConfig{}, errors.New("облачная модель недоступна. Проверьте HTTPS, список моделей и API-ключ провайдера")
	}
	return b.Provider, nil
}

func (m *Manager) validateCloud(s *saved, bind bool) error {
	for i := range s.Cloud {
		share := &s.Cloud[i]
		model := &share.Model
		if !model.Cloud || len(share.Clients) == 0 || len(share.Clients) > 128 {
			return errors.New("для каждой облачной модели укажите от 1 до 128 клиентов")
		}
		seen := map[string]bool{}
		for _, g := range share.Clients {
			if !mesh.Identifier.MatchString(g.ID) || strings.HasPrefix(g.ID, "ag_client_") || strings.HasPrefix(g.ID, "ag_node_") || strings.HasPrefix(g.ID, "sk-") || seen[g.ID] || g.Monthly < 0 || g.Monthly > 1_000_000_000_000 {
				return fmt.Errorf("%s · проверьте ID клиентов, повторы и месячные лимиты", model.ID)
			}
			seen[g.ID] = true
		}
		if share.Personal {
			continue // validated separately, including when hosting is disabled
		}
		p, err := m.cloudSource(model.ID)
		if err != nil {
			return fmt.Errorf("%s · %w", model.ID, err)
		}
		model.InputPrice, model.OutputPrice = p.Pricing.InputPer1M, p.Pricing.OutputPer1M
		identity := "cloud:" + p.Auth + ":" + p.Endpoint
		if bind {
			s.Bindings[model.ID] = identity
		}
		if s.Bindings[model.ID] != identity {
			return errors.New("изменился адрес облачного API. Подтвердите модели заново")
		}
	}
	return nil
}

func (m *Manager) offers(shares []CloudShare) ([]mesh.CloudOffer, error) {
	if len(shares) == 0 {
		return nil, nil
	}
	rows, err := m.readUsage(monthUTC())
	if err != nil {
		return nil, errors.New(accountError)
	}
	used := map[[2]string]int64{}
	for _, row := range rows {
		used[[2]string{row.Model, row.Client}] = row.Input + row.Output + row.Reserved
	}
	var offers []mesh.CloudOffer
	bindings := m.snapshot().Bindings
	var personalErr error
	for _, s := range shares {
		if s.Personal {
			if strings.HasPrefix(s.Model.ID, claudePrefix) {
				if id := m.claude.binding(context.Background(), false); id == "" {
					personalErr = errors.New(claudeLogin)
					continue
				} else if id != bindings[s.Model.ID] {
					personalErr = errors.New(claudeChanged)
					continue
				}
			} else if id := m.Registry.ChatGPTBinding(); id == "" {
				personalErr = errors.New(personalLogin)
				continue
			} else if id != bindings[s.Model.ID] {
				personalErr = errors.New(personalChanged)
				continue
			}
			if _, err := m.personalModel(s.Model.ID); err != nil {
				personalErr = err
				continue
			}
		} else if _, err := m.cloudSource(s.Model.ID); err != nil {
			continue
		}
		offer := mesh.CloudOffer{Model: s.Model}
		if s.Personal && !strings.HasPrefix(s.Model.ID, claudePrefix) {
			offer.Model.Specialty = "agentum-chatgpt"
		}
		for _, g := range s.Clients {
			if g.Monthly == 0 || used[[2]string{s.Model.ID, g.ID}] < g.Monthly {
				offer.Clients = append(offer.Clients, g.ID)
			}
		}
		if len(offer.Clients) > 0 {
			offers = append(offers, offer)
		}
	}
	return offers, personalErr
}

type generator interface {
	Generate(context.Context, string, []core.Message, []core.ToolSpec, openai.Sampling, func(core.StreamEvent) error, func(openai.Usage)) error
}

func (m *Manager) cloudClient(p resolver.ProviderConfig) (generator, error) {
	key := m.cloudKey(p)
	if key == "" {
		return nil, errors.New("нет ключа облачного API")
	}
	get := func() string { return key }
	if p.Auth == resolver.AnthropicAuth {
		cfg := anthropic.Config{Endpoint: p.Endpoint, APIKeyFunc: get}
		if m.cloudTransport != nil {
			cfg.Stream = &http.Client{Transport: m.cloudTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		}
		return anthropic.New(cfg)
	}
	return openai.New(openai.Config{Endpoint: p.Endpoint, APIKeyFunc: get, IncludeUsage: true, StreamTransport: m.cloudTransport})
}
