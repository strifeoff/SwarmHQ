package openai

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestModelWindowMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"local","context_length":500000,"n_ctx":"32768"},{"id":"other","context_length":{"unknown":true}},{"id":"basic"},{"id":"custom","max_model_len":65536}]}`)
	}))
	defer server.Close()
	c, err := New(Config{Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := c.Models(t.Context()); err != nil || len(ids) != 4 {
		t.Fatal(ids, err)
	}
	for id, want := range map[string]int{"local": 32768, "other": 0, "basic": 0, "custom": 65536} {
		if n := c.ContextSize(id); n != want {
			t.Errorf("%s window %d want %d", id, n, want)
		}
	}
}
