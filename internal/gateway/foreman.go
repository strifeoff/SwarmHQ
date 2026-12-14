package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/orchestr"
	"agentum/internal/policy"
	"agentum/internal/providers/openai"
)

// A public orchestrator request gets an isolated, inference-only project.
// It can never enter a desktop project or use a contributor's tool registry.
type team struct {
	g     *Gateway
	p     Principal
	mu    sync.Mutex
	used  openai.Usage
	calls int
}

func (t *team) Rules() orchestr.Routing {
	return orchestr.Routing{Enabled: true, Parallel: true, AutoModel: true, AutoNode: true, Reassign: true, Max: 4, Preference: "баланс скорости и качества"}
}
func (t *team) Nodes(context.Context) ([]mesh.Node, error) { return t.g.catalog(t.p.Group), nil }
func (t *team) LocalModels() []string                      { return nil }
func (t *team) Resolve(ref string) (core.Provider, string, error) {
	id, ok := strings.CutPrefix(ref, mesh.Prefix)
	if !ok || strings.Count(id, "/") < 2 {
		return nil, "", errors.New("explicit network destination required")
	}
	return t, id, nil
}
func (t *team) ProviderFor(ref string) (policy.ProviderInfo, error) {
	_, _, err := t.Resolve(ref)
	return policy.ProviderInfo{Name: "Network"}, err
}
func (t *team) Models(ctx context.Context) ([]string, error) {
	var ids []string
	for _, n := range t.g.catalog(t.p.Group) {
		if n.Online && !n.Paused {
			for _, m := range n.Models {
				ids = append(ids, n.ID+"/"+m.ID)
			}
		}
	}
	return ids, nil
}
func (t *team) Chat(ctx context.Context, ref string, msgs []core.Message) (string, error) {
	var acc core.Accumulator
	err := t.ChatStream(ctx, ref, msgs, nil, acc.Add)
	if err != nil {
		return "", err
	}
	msg, err := acc.Message()
	return msg.Content, err
}
func (t *team) ChatStream(ctx context.Context, ref string, msgs []core.Message, tools []core.ToolSpec, emit func(core.StreamEvent) error) error {
	return t.ChatStreamUsage(ctx, ref, msgs, tools, emit, nil)
}
func (t *team) ChatStreamUsage(ctx context.Context, ref string, msgs []core.Message, tools []core.ToolSpec, emit func(core.StreamEvent) error, usage func(openai.Usage)) error {
	_, id, err := t.Resolve(ref)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.calls++
	over := t.calls > 24
	t.mu.Unlock()
	if over {
		return errors.New("orchestration step limit")
	}
	b, err := json.Marshal(msgs)
	if err != nil || len(b) > mesh.MaxBody {
		return errors.New("messages too large")
	}
	request := mesh.Request{Model: id, Tools: tools, Stream: true}
	if err = json.Unmarshal(b, &request.Messages); err != nil {
		return err
	}
	u, err := t.g.infer(ctx, t.p, request, emit)
	if usage != nil {
		usage(u)
	}
	t.mu.Lock()
	t.used.PromptTokens += u.PromptTokens
	t.used.CompletionTokens += u.CompletionTokens
	t.mu.Unlock()
	return err
}
func (g *Gateway) orchestrate(ctx context.Context, p Principal, msgs []core.Message, emit emitFunc) (openai.Usage, error) {
	t := &team{g: g, p: p}
	model := mesh.Prefix + g.Foreman
	main := orchestr.SlotSpec{Role: orchestr.OrchestratorRole, Main: true, Model: model, BudgetTokens: 200000, System: "Ты Прораб. Доступны роли worker1, worker2, worker3 и worker4. Для каждой делегации явно указывай node и model из каталога, иначе используется твоя модель. Собирай результаты и дай пользователю итоговый ответ."}
	specs := []orchestr.SlotSpec{main}
	for i := 1; i <= 4; i++ {
		specs = append(specs, orchestr.SlotSpec{Role: fmt.Sprintf("worker%d", i), Model: model, BudgetTokens: 200000})
	}
	project, err := orchestr.NewProject(orchestr.Options{Provider: t, Network: t, Slots: specs})
	if err != nil {
		return t.used, err
	}
	defer project.Shutdown()
	last := msgs[len(msgs)-1]
	if len(last.Images) > 0 {
		return t.used, errors.New("use a direct model for multimodal prompts")
	}
	project.Main().RestoreHistory(msgs[:len(msgs)-1])
	project.Main().SetStreamer(func(_ *orchestr.Task, e core.StreamEvent) error {
		if e.Kind == core.EventText {
			return emit(e)
		}
		return nil
	})
	task, err := project.Spawn(main.Role, last.Content, "api")
	if err != nil {
		return t.used, err
	}
	select {
	case <-ctx.Done():
		return openai.Usage{}, ctx.Err()
	case <-task.Done():
	}
	t.mu.Lock()
	u := t.used
	t.mu.Unlock()
	return u, task.Err()
}
