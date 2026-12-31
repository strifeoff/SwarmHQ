package network

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"agentum/internal/mesh"
)

type PairAction struct {
	mesh.PairRequest
	URL     string `json:"url,omitempty"`
	Replace bool   `json:"replace,omitempty"`
}

func gatewayURL(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Path == "" && !strings.ContainsAny(base, "?#") && (u.Scheme == "https" || u.Scheme == "http" && loopback(u.Hostname()))
}

func pairRPC(ctx context.Context, base, key, op string, q mesh.PairRequest, out any) error {
	if !gatewayURL(base) {
		return errors.New("проверьте HTTPS-адрес Gateway без /v1")
	}
	status, err := call(ctx, base, key, "", "/api/node/pair/"+op, q, out)
	if err == nil && status == 200 {
		return nil
	}
	switch status {
	case 401:
		return errors.New("доступ устройства отозван или ключ не подходит")
	case 403:
		if op == "join" {
			return errors.New("этот режим не разрешён приглашением")
		}
		return errors.New("нужны права владельца сети")
	case 404:
		return errors.New("обновите Gateway для подключения по коду")
	case 410:
		return errors.New("код недействителен, уже использован или истёк")
	case 429:
		return errors.New("слишком много попыток. Попробуйте через минуту")
	}
	return errors.New("не удалось выполнить запрос. Проверьте адрес и доступность Gateway")
}

func (m *Manager) Pair(ctx context.Context, op string, a PairAction) (mesh.PairState, error) {
	var result mesh.PairState
	if op == "join" {
		return m.joinNetwork(ctx, a)
	}
	switch op {
	case "list", "invite", "cancel", "revoke":
	default:
		return result, errors.New("неизвестное действие")
	}
	current := m.snapshot()
	key := current.NodeKey
	if key == "" {
		key = current.ClientKey
	}
	if key == "" || current.Mode == "local" {
		return result, errors.New("сначала подключитесь к сети")
	}
	err := pairRPC(ctx, current.URL, key, op, a.PairRequest, &result)
	return result, err
}

func (m *Manager) joinNetwork(ctx context.Context, a PairAction) (mesh.PairState, error) {
	var result mesh.PairState
	m.life.Lock()
	defer m.life.Unlock()
	old := m.snapshot()
	if (old.ClientKey != "" || old.NodeKey != "" || old.Vault != "") && !a.Replace {
		return result, errors.New("подтвердите замену текущего подключения")
	}
	if len(old.Cloud) > 0 {
		return result, errors.New("перед заменой подключения отключите публикацию облачных моделей")
	}
	base := strings.TrimRight(strings.TrimSpace(a.URL), "/")
	q := a.PairRequest
	q.Name = strings.TrimSpace(q.Name)
	if !mesh.PairMode(q.Mode) || q.Name == "" || len(q.Name) > 96 || len(q.Code) < 16 || len(q.Code) > 64 {
		return result, errors.New("проверьте код, режим и имя устройства")
	}
	var keys mesh.PairKeys
	if err := pairRPC(ctx, base, "", "join", q, &keys); err != nil {
		return result, err
	}
	if !mesh.Identifier.MatchString(keys.ID) || (keys.Client != "") != (q.Mode != "node") || (keys.Node != "") != (q.Mode != "client") || len(keys.Node) > 160 || len(keys.Client) > 160 {
		return result, errors.New("неверный ответ Gateway")
	}
	// Existing grants and routing rules must not cross a network boundary.
	c := Config{Mode: q.Mode, Device: q.Name, URL: base, ClientKey: keys.Client, NodeKey: keys.Node, Limit: 1, LocalFirst: true}
	c.Routing.Max = 4
	c.Routing.Preference = "баланс"
	c.Routing.AutoNode = true
	c.Routing.AutoModel = true
	c.Routing.Parallel = true
	cfg := saved{Config: c, Bindings: map[string]string{}, PairedID: keys.ID}
	if err := m.validate(&cfg, true); err != nil {
		return result, err
	}
	raw, _ := json.Marshal(pairSecret{base, keys})
	secureCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	var err error
	cfg.Vault, err = sealPair(secureCtx, raw)
	if err != nil || m.persist(cfg) != nil {
		return result, errors.New("не удалось сохранить подключение. Отзовите " + keys.ID + " на основном ПК и создайте новый код")
	}
	result.ID = keys.ID
	return result, nil
}

type pairSecret struct {
	URL  string
	Keys mesh.PairKeys
}

func restorePair(s *saved) error {
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	data, err := unsealPair(ctx, s.Vault)
	var record pairSecret
	if err != nil || json.Unmarshal(data, &record) != nil || record.URL != s.URL || record.Keys.ID != s.PairedID || record.Keys.ID == "" {
		return errors.New("хранилище устройства недоступно. Проверьте вход в систему или подключитесь по новому коду")
	}
	s.ClientKey, s.NodeKey = record.Keys.Client, record.Keys.Node
	return nil
}
