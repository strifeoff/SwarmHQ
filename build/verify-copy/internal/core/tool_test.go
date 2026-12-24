package core

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// fakeTool is a stub Tool used to exercise the registry.
type fakeTool struct {
	name   string
	output string
	err    error
	params map[string]any
	seen   json.RawMessage
}

func (t *fakeTool) Name() string        { return t.name }
func (t *fakeTool) Description() string { return "test tool" }
func (t *fakeTool) Parameters() map[string]any {
	if t.params != nil {
		return t.params
	}
	return map[string]any{"type": "object"}
}

func (t *fakeTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	t.seen = args
	return t.output, t.err
}

func TestToolRegistrySpecs(t *testing.T) {
	r := NewToolRegistry()
	if r.Len() != 0 || len(r.Names()) != 0 || len(r.Specs()) != 0 {
		t.Fatal("new registry is not empty")
	}
	for _, name := range []string{"zeta", "alpha"} {
		if err := r.Register(&fakeTool{name: name, output: name}); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.Names(); !reflect.DeepEqual(got, []string{"alpha", "zeta"}) {
		t.Errorf("Names() = %v, want sorted names", got)
	}
	if r.Len() != 2 {
		t.Errorf("Len() = %d, want 2", r.Len())
	}
	if tool, ok := r.Get("alpha"); !ok || tool.Name() != "alpha" {
		t.Errorf("Get(alpha) = %v, %v", tool, ok)
	}
	if _, ok := r.Get("missing"); ok {
		t.Error("Get(missing) reported a tool")
	}
	body, err := json.Marshal(r.Specs())
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"type":"function","function":{"name":"alpha","description":"test tool","parameters":{"type":"object"}}},` +
		`{"type":"function","function":{"name":"zeta","description":"test tool","parameters":{"type":"object"}}}]`
	if string(body) != want {
		t.Errorf("Specs() JSON:\n got %s\nwant %s", body, want)
	}
	custom := &fakeTool{name: "custom", params: map[string]any{"type": "object", "required": []string{"text"}}}
	if spec := Spec(custom); spec.Type != "function" || spec.Function.Name != "custom" || spec.Function.Parameters["required"] == nil {
		t.Errorf("Spec() = %+v", spec)
	}
}

func TestToolRegistryRegisterRejects(t *testing.T) {
	r := NewToolRegistry()
	if err := r.Register(nil); err == nil {
		t.Error("accepted a nil tool")
	}
	for _, name := range []string{"", "has space", "dot.ted", strings.Repeat("a", 65), "инструмент"} {
		if err := r.Register(&fakeTool{name: name}); err == nil {
			t.Errorf("accepted name %q", name)
		}
	}
	for _, name := range []string{"a", "A_1-b"} {
		if err := r.Register(&fakeTool{name: name}); err != nil {
			t.Errorf("rejected name %q: %v", name, err)
		}
	}
	if err := r.Register(&fakeTool{name: "a"}); err == nil {
		t.Error("accepted a duplicate name")
	}
	if r.Len() != 2 {
		t.Errorf("Len() = %d, want 2", r.Len())
	}
}

func TestNilRegistry(t *testing.T) {
	var r *ToolRegistry
	if r.Len() != 0 || r.Names() != nil || r.Specs() != nil {
		t.Error("nil registry is not empty")
	}
	if _, ok := r.Get("echo"); ok {
		t.Error("nil registry returned a tool")
	}
	if _, err := r.Run(context.Background(), ToolCall{Name: "echo"}); err == nil {
		t.Error("nil registry ran a tool")
	}
}

var errTool = errors.New("tool failure")

func TestToolRegistryRun(t *testing.T) {
	tool := &fakeTool{name: "echo", output: "результат"}
	r := NewToolRegistry()
	if err := r.Register(tool); err != nil {
		t.Fatal(err)
	}
	out, err := r.Run(context.Background(), ToolCall{Name: "echo", Arguments: json.RawMessage(`{"text":"привет"}`)})
	if err != nil || out != "результат" {
		t.Fatalf("Run() = %q, %v", out, err)
	}
	if string(tool.seen) != `{"text":"привет"}` {
		t.Errorf("tool saw %s", tool.seen)
	}
	// Empty arguments become an empty object, and surrounding space is trimmed.
	if _, err := r.Run(context.Background(), ToolCall{Name: "echo"}); err != nil {
		t.Fatal(err)
	}
	if string(tool.seen) != "{}" {
		t.Errorf("empty arguments became %s, want {}", tool.seen)
	}
	if _, err := r.Run(context.Background(), ToolCall{Name: "echo", Arguments: json.RawMessage("  {\"a\":1} ")}); err != nil {
		t.Fatal(err)
	}
	if string(tool.seen) != `{"a":1}` {
		t.Errorf("arguments were not trimmed: %s", tool.seen)
	}
	bad := []struct {
		name string
		args json.RawMessage
	}{
		{"missing", nil},
		{"echo", json.RawMessage(`not json`)},
		{"echo", json.RawMessage(`[1,2]`)},
		{"echo", json.RawMessage(`"text"`)},
		{"nosuch", json.RawMessage(`{}`)},
	}
	for _, test := range bad {
		if _, err := r.Run(context.Background(), ToolCall{Name: test.name, Arguments: test.args}); err == nil {
			t.Errorf("Run(%q, %s) accepted bad input", test.name, test.args)
		}
	}
	if _, err := r.Run(context.Background(), ToolCall{}); err == nil {
		t.Error("accepted a call without a name")
	}
	if err := r.Register(&fakeTool{name: "broken", err: errTool}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), ToolCall{Name: "broken"}); !errors.Is(err, errTool) {
		t.Errorf("Run() error = %v, want %v", err, errTool)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Run(ctx, ToolCall{Name: "echo"}); !errors.Is(err, context.Canceled) {
		t.Errorf("Run() error = %v, want context.Canceled", err)
	}
}

func TestToolRegistrySubset(t *testing.T) {
	r := NewToolRegistry()
	for _, name := range []string{"alpha", "beta", "gamma"} {
		if err := r.Register(&fakeTool{name: name, output: name}); err != nil {
			t.Fatal(err)
		}
	}
	sub, err := r.Subset([]string{"gamma", "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if got := sub.Names(); !reflect.DeepEqual(got, []string{"alpha", "gamma"}) {
		t.Errorf("Subset() names = %v", got)
	}
	if _, err := r.Subset([]string{"alpha", "missing"}); err == nil {
		t.Error("accepted an unknown tool name")
	}
	if _, err := r.Subset([]string{"alpha", "alpha"}); err == nil {
		t.Error("accepted a repeated tool name")
	}
	var empty *ToolRegistry
	if _, err := empty.Subset([]string{"alpha"}); err == nil {
		t.Error("nil registry returned a subset")
	}
	if sub, err := empty.Subset(nil); err != nil || sub.Len() != 0 {
		t.Errorf("nil registry subset = %v, %v", sub, err)
	}
}

func TestToolCallJSON(t *testing.T) {
	call := ToolCall{ID: "call_1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`)}
	body, err := json.Marshal(Message{Role: "assistant", ToolCalls: []ToolCall{call}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function",` +
		`"function":{"name":"echo","arguments":"{\"text\":\"hi\"}"}}]}`
	if string(body) != want {
		t.Errorf("marshaled message:\n got %s\nwant %s", body, want)
	}
	plain, err := json.Marshal(Message{Role: "user", Content: "привет"})
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != `{"role":"user","content":"привет"}` {
		t.Errorf("plain message = %s", plain)
	}
	if missing, err := json.Marshal(ToolCall{ID: "c", Name: "echo"}); err != nil {
		t.Fatal(err)
	} else if string(missing) != `{"id":"c","type":"function","function":{"name":"echo","arguments":"{}"}}` {
		t.Errorf("empty arguments marshaled as %s", missing)
	}

	for _, test := range []struct {
		name string
		body string
		want ToolCall
	}{
		{"nested", `{"id":"a","type":"function","function":{"name":"echo","arguments":"{\"t\":1}"}}`,
			ToolCall{ID: "a", Name: "echo", Arguments: json.RawMessage(`{"t":1}`)},
		},
		{"flat object", `{"id":"a","name":"echo","arguments":{"t":2}}`,
			ToolCall{ID: "a", Name: "echo", Arguments: json.RawMessage(`{"t":2}`)},
		},
		{"flat string", `{"id":"a","name":"echo","arguments":"{\"t\":3}"}`,
			ToolCall{ID: "a", Name: "echo", Arguments: json.RawMessage(`{"t":3}`)},
		},
		{"no arguments", `{"id":"a","function":{"name":"echo"}}`,
			ToolCall{ID: "a", Name: "echo", Arguments: json.RawMessage(`{}`)},
		},
		{"empty string arguments", `{"id":"a","function":{"name":"echo","arguments":""}}`,
			ToolCall{ID: "a", Name: "echo", Arguments: json.RawMessage(`{}`)},
		},
	} {
		var got ToolCall
		if err := json.Unmarshal([]byte(test.body), &got); err != nil {
			t.Errorf("%s: %v", test.name, err)
			continue
		}
		if got.ID != test.want.ID || got.Name != test.want.Name || string(got.Arguments) != string(test.want.Arguments) {
			t.Errorf("%s: got %+v (%s), want %+v (%s)", test.name, got, got.Arguments, test.want, test.want.Arguments)
		}
	}
	for _, body := range []string{`{"function":{"name":"echo","arguments":"{\"t\":"}}`, `{"function":{"name":"echo","arguments":"oops"}}`} {
		var got ToolCall
		if err := json.Unmarshal([]byte(body), &got); err == nil {
			t.Errorf("accepted invalid arguments %s: %+v", body, got)
		}
	}
	var invalid ToolCall
	if err := json.Unmarshal([]byte(`{`), &invalid); err == nil {
		t.Error("accepted malformed JSON")
	}
}
