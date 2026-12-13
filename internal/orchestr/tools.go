package orchestr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/policy"
)

// artifactTools maps a pool tool name to the argument that carries the path of
// the file the tool writes; the file becomes an artifact of the running task.
var artifactTools = map[string]string{"write_file": "path", "edit_file": "path"}

// maxCollectRunes bounds the worker reply the orchestrator receives, so one
// verbose worker cannot bloat the orchestrator context.
const maxCollectRunes = 4000

// sourceModel marks a task spawned by the orchestrator through a tool call.
const sourceModel = "model"

// spawnTaskTool hands a task to a slot and returns its identifier at once.
type spawnTaskTool struct{ proj *Project }

func (spawnTaskTool) Name() string { return "spawn_task" }

func (spawnTaskTool) Description() string {
	return "Делегировать задачу слоту и сразу получить её идентификатор. Аргументы: role — роль слота, prompt — текст задачи, policy — необязательная политика данных, которая не может быть шире политики проекта."
}

func (t spawnTaskTool) Parameters() map[string]any {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"role":   map[string]any{"type": "string", "description": "роль слота-исполнителя"},
			"prompt": map[string]any{"type": "string", "description": "текст задачи"},
			"policy": map[string]any{"type": "object", "description": "необязательная политика данных задачи; наследует политику проекта и не может её расширить"},
		},
		"required": []string{"role", "prompt"},
	}
	if t.proj != nil && t.proj.rules().Enabled {
		props := schema["properties"].(map[string]any)
		props["node"] = map[string]any{"type": "string", "description": "ID вычислительного узла из list_nodes"}
		props["model"] = map[string]any{"type": "string", "description": "ID модели (провайдер/модель) из list_models"}
	}
	return schema
}

func (t spawnTaskTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Role   string          `json:"role"`
		Prompt string          `json:"prompt"`
		Policy json.RawMessage `json:"policy,omitempty"`
		Node   string          `json:"node"`
		Model  string          `json:"model"`
	}
	if err := decodeArgs(args, &input); err != nil {
		return "", err
	}
	if strings.TrimSpace(input.Role) == "" || strings.TrimSpace(input.Prompt) == "" {
		return "", errors.New("нужны аргументы role и prompt")
	}
	// A worker inherits the policy of the project; a policy handed with the
	// task may narrow it, but never widen it.
	var child *policy.DataPolicy
	if len(strings.TrimSpace(string(input.Policy))) > 0 && string(input.Policy) != "null" {
		if err := json.Unmarshal(input.Policy, &child); err != nil {
			return "", fmt.Errorf("политика не разобрана: %w", err)
		}
		if err := t.proj.checkDelegatedPolicy(child); err != nil {
			t.proj.journal.Record(input.Role, agentlog.KindPolicyDenied, map[string]string{
				"tool_or_provider": "spawn_task",
				"reason":           err.Error(),
			})
			return "", err
		}
	}
	task, err := t.proj.delegate(ctx, input.Role, input.Prompt, input.Node, input.Model, child)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("задача %s передана в слот %s", task.ID, task.Role), nil
}

// checkTaskTool reports the state of a task without waiting for it.
type checkTaskTool struct{ proj *Project }

func (checkTaskTool) Name() string { return "check_task" }

func (checkTaskTool) Description() string {
	return "Проверить состояние задачи. Аргумент: taskID — идентификатор задачи."
}

func (checkTaskTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"taskID": map[string]any{"type": "string", "description": "идентификатор задачи"},
		},
		"required": []string{"taskID"},
	}
}

func (t checkTaskTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		TaskID string `json:"taskID"`
	}
	if err := decodeArgs(args, &input); err != nil {
		return "", err
	}
	task, err := t.proj.Task(input.TaskID)
	if err != nil {
		return "", err
	}
	switch task.State() {
	case StateRunning:
		return fmt.Sprintf("%s: выполняется", task.ID), nil
	case StateDone:
		return fmt.Sprintf("%s: выполнена", task.ID), nil
	case StateCancelled:
		return fmt.Sprintf("%s: отменена", task.ID), nil
	default:
		return "", fmt.Errorf("%s: ошибка: %v", task.ID, task.Err())
	}
}

// collectResultTool waits for a task and returns its result in compressed
// form: the reply text and the artifact paths, if the worker wrote any.
type collectResultTool struct{ proj *Project }

func (collectResultTool) Name() string { return "collect_result" }

func (collectResultTool) Description() string {
	return "Дождаться завершения задачи и получить её результат. Аргумент: taskID — идентификатор задачи."
}

func (collectResultTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"taskID": map[string]any{"type": "string", "description": "идентификатор задачи"},
		},
		"required": []string{"taskID"},
	}
}

func (t collectResultTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		TaskID string `json:"taskID"`
	}
	if err := decodeArgs(args, &input); err != nil {
		return "", err
	}
	task, err := t.proj.Task(input.TaskID)
	if err != nil {
		return "", err
	}
	select {
	case <-task.Done():
	case <-ctx.Done():
		return "", ctx.Err()
	}
	switch task.State() {
	case StateDone:
		// The result of a worker passes the same data policy checks as any
		// other answer before it reaches the orchestrator.
		if task.Model != "" {
			if err := t.proj.checkTarget(task.Role, task.Model, task.child); err != nil {
				return "", err
			}
		} else if slot, ok := t.proj.Slot(task.Role); ok {
			if err := t.proj.checkSlot(slot); err != nil {
				return "", err
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "результат задачи %s (слот %s):\n%s", task.ID, task.Role, clip(task.Result(), maxCollectRunes))
		if artifact := task.Artifact(); artifact != "" {
			fmt.Fprintf(&b, "\nартефакт: %s", artifact)
		}
		return b.String(), nil
	case StateCancelled:
		return "", fmt.Errorf("задача %s отменена", task.ID)
	default:
		return "", fmt.Errorf("задача %s завершилась с ошибкой: %v", task.ID, task.Err())
	}
}

// listTasksTool reports the recent tasks of the project, so the orchestrator
// can see what its workers hold without guessing the identifiers.
type listTasksTool struct{ proj *Project }

func (listTasksTool) Name() string { return "list_tasks" }

func (listTasksTool) Description() string {
	return "Список последних задач проекта: идентификатор, роль, состояние и начало текста задачи. Аргументы: limit — максимум задач в списке (по умолчанию 20, не более 100)."
}

func (listTasksTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"limit": map[string]any{"type": "integer", "description": "максимум задач в списке (по умолчанию 20)"},
		},
	}
}

func (t listTasksTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Limit int `json:"limit"`
	}
	if err := decodeArgs(args, &input); err != nil {
		return "", err
	}
	if input.Limit <= 0 {
		input.Limit = 20
	}
	if input.Limit > 100 {
		input.Limit = 100
	}
	tasks := t.proj.Tasks()
	over := len(tasks) - input.Limit
	if over > 0 {
		tasks = tasks[over:]
	}
	if len(tasks) == 0 {
		return "задач нет", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "задач в списке: %d\n", len(tasks))
	for _, task := range tasks {
		fmt.Fprintf(&b, "%s | %s | %s | %s\n", task.ID, task.Role, task.State(), clip(task.Prompt, 80))
	}
	return b.String(), nil
}

// cancelTaskTool cancels a running or queued task: the orchestrator's way to
// pull a worker that went off track instead of letting it burn its budget.
type cancelTaskTool struct{ proj *Project }

// sendMessageTool steers a running task with a message: the worker reads it on
// its next step, so a small correction never costs a cancel and a re-spawn.
type sendMessageTool struct{ proj *Project }

func (sendMessageTool) Name() string { return "send_message" }

func (sendMessageTool) Description() string {
	return "Отправить уточняющее сообщение в уже выполняющуюся задачу: исполнитель увидит его на следующем шаге и учтёт, не прерывая работу. Используйте вместо cancel_task, когда задачу нужно просто направить, а не отменять. Аргументы: taskID — идентификатор выполняющейся задачи; message — текст сообщения."
}

func (sendMessageTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"taskID":  map[string]any{"type": "string", "description": "идентификатор выполняющейся задачи"},
			"message": map[string]any{"type": "string", "description": "текст сообщения исполнителю"},
		},
		"required": []string{"taskID", "message"},
	}
}

func (t sendMessageTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		TaskID  string `json:"taskID"`
		Message string `json:"message"`
	}
	if err := decodeArgs(args, &input); err != nil {
		return "", err
	}
	id := strings.TrimSpace(input.TaskID)
	if id == "" {
		return "", errors.New("не передан аргумент taskID")
	}
	if err := t.proj.SendMessage(id, input.Message); err != nil {
		return "", err
	}
	return fmt.Sprintf("сообщение доставлено в задачу %s: исполнитель увидит его на следующем шаге", id), nil
}

func (cancelTaskTool) Name() string { return "cancel_task" }

func (cancelTaskTool) Description() string {
	return "Отменить выполняющуюся или поставленную в очередь задачу. Используйте, когда задача ушла в сторону, зациклилась или съедает бюджет: отмените её и делегируйте заново с уточнённым prompt. Аргумент: taskID — идентификатор задачи."
}

func (cancelTaskTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"taskID": map[string]any{"type": "string", "description": "идентификатор задачи"},
		},
		"required": []string{"taskID"},
	}
}

func (t cancelTaskTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		TaskID string `json:"taskID"`
	}
	if err := decodeArgs(args, &input); err != nil {
		return "", err
	}
	id := strings.TrimSpace(input.TaskID)
	if id == "" {
		return "", errors.New("не передан аргумент taskID")
	}
	if _, err := t.proj.Task(id); err != nil {
		return "", err
	}
	if err := t.proj.Cancel(id); err != nil {
		return "", err
	}
	return fmt.Sprintf("задача %s отменяется", id), nil
}

// artifactTool wraps a pool tool and records the file it writes as an artifact
// of the task currently running in the slot.
type artifactTool struct {
	core.Tool
	slot *Slot
	arg  string
}

func (a *artifactTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	out, err := a.Tool.Run(ctx, args)
	if err == nil {
		if path, ok := stringArg(args, a.arg); ok {
			a.slot.recordArtifact(path)
		}
	}
	return out, err
}

// decodeArgs parses tool arguments, reporting a Russian error like the other
// tools of the CLI.
func decodeArgs(args json.RawMessage, out any) error {
	if err := json.Unmarshal(args, out); err != nil {
		return fmt.Errorf("аргументы не разобраны: %w", err)
	}
	return nil
}

// stringArg reads one string argument of a tool call.
func stringArg(args json.RawMessage, name string) (string, bool) {
	var input map[string]any
	if json.Unmarshal(args, &input) != nil {
		return "", false
	}
	value, ok := input[name].(string)
	if !ok || value == "" {
		return "", false
	}
	return value, true
}
