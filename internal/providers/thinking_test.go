package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

func TestThinkingIsLocalOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Effort string `json:"reasoning_effort"`
			Model  string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if (in.Model == "direct") != (in.Effort == "") {
			t.Errorf("mode %q on %q", in.Effort, in.Model)
		}
		if in.Model == "rejected" {
			http.Error(w, "unknown parameter reasoning_effort", 422)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"Фрагмент \"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"потока\",\"content\":\"готово\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	reg := registryFor(t, fmt.Sprintf(`{"providers":[{"name":"Strata","endpoint":%q,"fallback":"Strata/other"},{"name":"external","endpoint":"https://example.org/v1","local":true}]}`, srv.URL))
	if !reg.LocalReasoning("Strata/model") || reg.LocalReasoning("external/model") {
		t.Fatal("wrong endpoint classification")
	}
	var buf core.ThinkingBuffer
	ctx := core.WithThinkingBuffer(core.WithReasoning(t.Context(), "none"), &buf)
	// A standalone transport (including a gateway) lacks the direct-local marker.
	c, err := openai.New(openai.Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Chat(ctx, "direct", nil); err != nil || buf.Snapshot().Text != "" {
		t.Fatal("unmarked request", err)
	}
	reply, err := reg.Chat(ctx, "Strata/model", nil)
	if v := buf.Snapshot(); err != nil || reply != "готово" || v.Text != "Фрагмент потока" || !v.Ignored {
		t.Fatal(reply, err, v)
	}
	if _, err := reg.Chat(ctx, "Strata/rejected", nil); !errors.Is(err, core.ErrThinkingRejected) {
		t.Fatal("server rejection was masked", err)
	}
}

func TestThinkingTailBounded(t *testing.T) {
	var buf core.ThinkingBuffer
	ctx, cancel := context.WithCancel(core.WithLocalReasoning(core.WithThinkingBuffer(t.Context(), &buf)))
	core.StreamReasoning(ctx, strings.Repeat("💡проверка генерации модели 1234567 ", 1000))
	core.StreamReasoning(ctx, "тест")
	cancel()
	core.StreamReasoning(ctx, "stale")
	v := buf.Snapshot()
	if !utf8.ValidString(v.Text) || len(v.Text) > 16384 || !strings.HasSuffix(v.Text, "тест") || v.Ignored {
		t.Fatal("bad preview", len(v.Text))
	}
}
