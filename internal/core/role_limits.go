package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RoleLimits is stored with a chat role. The context applies to a single
// generation, while task and session budgets count repeated inputs too.
type RoleLimits struct {
	CheckMinutes  int  `json:"checkMinutes"`
	FirstTokenSec int  `json:"firstTokenSec"`
	IdleSec       int  `json:"idleSec"`
	MaxRunSec     int  `json:"maxRunSec"`
	Retries       int  `json:"retries"`
	AutoContext   bool `json:"autoContext"`
	ContextSize   int  `json:"contextSize"`
	Threshold     int  `json:"threshold"`
	Compress      bool `json:"compress"`
	KeepFacts     bool `json:"keepFacts"`
	Unlimited     bool `json:"unlimited"`
	TaskTokens    int  `json:"taskTokens"`
	SessionTokens int  `json:"sessionTokens"`
	DetectRepeats bool `json:"detectRepeats"`
	StopStalled   bool `json:"stopStalled"`
	MaxErrors     int  `json:"maxErrors"`
}

func DefaultRoleLimits() RoleLimits {
	return RoleLimits{AutoContext: true, ContextSize: 500000, Threshold: 80, Compress: true, KeepFacts: true,
		Unlimited: true, DetectRepeats: true, StopStalled: true, MaxErrors: 3,
		FirstTokenSec: 300, IdleSec: 180, Retries: 3, CheckMinutes: 5}
}

func (l *RoleLimits) UnmarshalJSON(b []byte) error {
	type plain RoleLimits
	out := plain(DefaultRoleLimits())
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}
	*l = RoleLimits(out)
	return nil
}

func (l RoleLimits) Validate() error {
	switch {
	case l.CheckMinutes < 0 || l.CheckMinutes > 120:
		return errors.New("интервал проверки от 0 до 120 минут")
	case l.FirstTokenSec < 0 || l.FirstTokenSec > 86400 || l.IdleSec < 0 || l.IdleSec > 86400 || l.MaxRunSec < 0 || l.MaxRunSec > 604800 || l.Retries < 0 || l.Retries > 10:
		return errors.New("проверьте время ожидания модели и число повторов")
	case l.ContextSize < 1024 || l.ContextSize > 10000000:
		return errors.New("контекст должен быть от 1 024 до 10 000 000 токенов")
	case l.Threshold < 10 || l.Threshold > 100:
		return errors.New("порог сжатия должен быть от 10 до 100 %")
	case l.MaxErrors < 1 || l.MaxErrors > 100:
		return errors.New("допустимо от 1 до 100 повторов ошибки")
	case l.TaskTokens < 0 || l.SessionTokens < 0 || int64(l.TaskTokens) > 9007199254740991 || int64(l.SessionTokens) > 9007199254740991:
		return errors.New("недопустимый бюджет токенов")
	case !l.Unlimited && l.TaskTokens == 0 && l.SessionTokens == 0:
		return errors.New("укажите лимит задачи или сессии либо выберите «Без ограничений»")
	}
	return nil
}

var ErrNoProgress = errors.New("задача остановлена без прогресса")

// A guard belongs to a single Run. Changing output is progress, even for
// identical calls. Hash the observations so large tool responses are not retained.
type loopGuard struct {
	limits     *RoleLimits
	failures   map[[32]byte]int
	recent     [][32]byte
	lastAction [32]byte
	repeats    int
	stalled    int
}

func (g *loopGuard) check(calls []ToolCall, results []Message) error {
	l := g.limits
	if l == nil {
		return nil
	}
	actions, outputs := sha256.New(), sha256.New()
	failed := 0
	for i, c := range calls {
		var args any
		if json.Unmarshal(c.Arguments, &args) != nil {
			args = string(c.Arguments)
		}
		data, _ := json.Marshal(args)
		fmt.Fprintf(actions, "%s:%d:%s;", c.Name, len(data), data)
		out := results[i].Content
		fmt.Fprintf(outputs, "%s:%d:%s;", c.Name, len(out), out)
		if strings.HasPrefix(out, "tool "+c.Name+" failed: ") {
			failed++
			if g.failures == nil {
				g.failures = map[[32]byte]int{}
			}
			key := sha256.Sum256([]byte(out))
			g.failures[key]++
			if g.failures[key] >= l.MaxErrors {
				return fmt.Errorf("%w. Инструмент %s вернул одну ошибку %d раз. %s", ErrNoProgress, c.Name, l.MaxErrors, shortExcerpt(out, 300))
			}
		}
	}
	if failed == 0 {
		g.failures = nil
	}
	if failed > 0 && !l.StopStalled {
		return nil
	}
	// Do not mistake multiple legitimate steps for an endless loop.
	result := [32]byte(outputs.Sum(nil))
	action := sha256.Sum256(append(actions.Sum(nil), result[:]...))
	if action != g.lastAction {
		g.repeats = 0
	}
	g.lastAction = action
	g.repeats++
	if failed == 0 && l.DetectRepeats && g.repeats >= 3 {
		return fmt.Errorf("%w. Действие %s трижды дало одинаковый результат", ErrNoProgress, calls[0].Name)
	}
	if !l.StopStalled {
		return nil
	}
	if failed == len(calls) {
		g.stalled++
		if g.stalled >= max(6, l.MaxErrors) {
			return fmt.Errorf("%w. Последние %d шагов завершились ошибками", ErrNoProgress, g.stalled)
		}
		return nil
	}
	g.stalled = 0
	g.recent = append(g.recent, action)
	if len(g.recent) > 24 {
		g.recent = g.recent[1:]
	}
	for period := 1; period <= 8; period++ {
		n := len(g.recent)
		if n < max(6, period*3) {
			continue
		}
		same := true
		for i := n - max(6, period*3); i < n-period; i++ {
			if g.recent[i] != g.recent[i+period] {
				same = false
				break
			}
		}
		if same {
			return fmt.Errorf("%w. Инструменты повторяют цикл из %d действий", ErrNoProgress, period)
		}
	}
	return nil
}
