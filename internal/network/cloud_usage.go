package network

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
	"github.com/gofrs/flock"
)

const accountError = "Не удалось учесть расход облака. До проверки .agentum/cloud-usage.json доступ закрыт."

var errQuota = errors.New("Месячный лимит клиента исчерпан или недостаточен для этого запроса")

type CloudUsage struct {
	Month     string  `json:"month"`
	Client    string  `json:"client"`
	Model     string  `json:"model"`
	Requests  int64   `json:"requests"`
	Input     int64   `json:"input"`
	Output    int64   `json:"output"`
	Reserved  int64   `json:"reserved"`
	Estimated int64   `json:"estimated"`
	Errors    int64   `json:"errors"`
	Cost      float64 `json:"cost"`
}

func monthUTC() string               { return time.Now().UTC().Format("2006-01") }
func (m *Manager) usagePath() string { return filepath.Join(filepath.Dir(m.file), "cloud-usage.json") }

func (m *Manager) loadLedger() ([]CloudUsage, error) {
	data, err := os.ReadFile(m.usagePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var rows []CloudUsage
	if err != nil || json.Unmarshal(data, &rows) != nil || rows == nil {
		return nil, errors.New(accountError)
	}
	seen := map[[3]string]bool{}
	for _, row := range rows {
		k := [3]string{row.Month, row.Client, row.Model}
		if seen[k] || row.Model == "" || row.Month == "" || !mesh.Identifier.MatchString(row.Client) || row.Input < 0 || row.Output < 0 || row.Reserved < 0 || row.Input > 1<<60 || row.Output > 1<<60 || row.Reserved > 1<<60 {
			return nil, errors.New(accountError)
		}
		seen[k] = true
	}
	return rows, nil
}
func (m *Manager) readUsage(month string) ([]CloudUsage, error) {
	rows, err := m.loadLedger()
	if err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, r := range rows {
		if r.Month == month {
			out = append(out, r)
		}
	}
	return out, nil
}

// Persist a reservation before contacting the paid API. All contours sharing
// this profile serialize updates, including a restart with requests in flight.
func (m *Manager) updateUsage(key CloudUsage, update func(*CloudUsage) error) error {
	path := m.usagePath()
	lock := flock.New(path + ".lock")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defer lock.Close()
	if ok, err := lock.TryLockContext(ctx, 10*time.Millisecond); err != nil || !ok {
		return errors.New(accountError)
	}
	rows, err := m.loadLedger()
	if err != nil {
		return err
	}
	index := len(rows)
	for i, r := range rows {
		if r.Month == key.Month && r.Model == key.Model && r.Client == key.Client {
			index = i
			break
		}
	}
	if index == len(rows) {
		rows = append(rows, key)
	}
	if err = update(&rows[index]); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cloud-")
	if err != nil {
		return errors.New(accountError)
	}
	defer os.Remove(tmp.Name())
	e := json.NewEncoder(tmp).Encode(rows)
	if errors.Join(e, tmp.Sync(), tmp.Close()) != nil || os.Rename(tmp.Name(), path) != nil {
		return errors.New(accountError)
	}
	return nil
}

type reservation struct {
	key      CloudUsage
	amount   int64
	input    int
	sampling openai.Sampling
}

func (m *Manager) reserve(req mesh.Request, msgs []core.Message, p resolver.ProviderConfig, g Grant) (reservation, error) {
	r := reservation{key: CloudUsage{Month: monthUTC(), Model: req.Model, Client: g.ID}, input: core.MessagesTokens(msgs) + 4*len(msgs), sampling: req.Sampling}
	if len(req.Tools) > 0 {
		b, _ := json.Marshal(req.Tools)
		r.input += core.EstimateTokens(string(b))
	}
	err := m.updateUsage(r.key, func(row *CloudUsage) error {
		limit := req.MaxTokens
		if req.MaxCompletionTokens > 0 && (limit == 0 || limit > req.MaxCompletionTokens) {
			limit = req.MaxCompletionTokens
		}
		if g.Monthly > 0 {
			remaining := g.Monthly - row.Input - row.Output - row.Reserved - int64(r.input)
			if remaining <= 0 {
				return errQuota
			}
			if limit == 0 {
				limit = 8192
			}
			limit = int(min(int64(limit), remaining))
		}
		u, _ := url.Parse(p.Endpoint)
		r.sampling.MaxTokens, r.sampling.MaxCompletionTokens = limit, 0
		if strings.EqualFold(u.Hostname(), "api.openai.com") || req.MaxCompletionTokens > 0 && !strings.Contains(strings.ToLower(u.Hostname()), "deepseek.com") {
			r.sampling.MaxTokens, r.sampling.MaxCompletionTokens = 0, limit
		}
		r.amount = int64(r.input + limit)
		row.Reserved += r.amount
		row.Requests++
		return nil
	})
	return r, err
}

func (m *Manager) settle(r reservation, p resolver.ProviderConfig, u openai.Usage, estimated, failed bool) error {
	return m.updateUsage(r.key, func(row *CloudUsage) error {
		if row.Reserved < r.amount {
			return errors.New(accountError)
		}
		row.Reserved -= r.amount
		row.Input += int64(u.PromptTokens)
		row.Output += int64(u.CompletionTokens)
		if estimated {
			row.Estimated++
		}
		if failed {
			row.Errors++
		}
		row.Cost += (float64(u.PromptTokens)*p.Pricing.InputPer1M + float64(u.CompletionTokens)*p.Pricing.OutputPer1M) / 1e6
		return nil
	})
}
