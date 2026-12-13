package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// policySettings writes a settings.json with a local provider "lan" whose
// fallback points at a cloud provider "openai" marked as not local. The cloud
// endpoint is a test server, so the test can count what reaches it.
func policySettings(t *testing.T, lanURL, cloudURL string) string {
	t.Helper()
	body := fmt.Sprintf(`{"model":"","providers":[
		{"name":"lan","endpoint":%q,"models":["main"],"fallback":"openai/gpt-4o"},
		{"name":"openai","endpoint":%q,"local":false,"models":["gpt-4o"]}
	]}`, lanURL, cloudURL)
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// cloudServer answers chat completions and counts every request, so a test
// can prove that nothing ever reached it.
type cloudServer struct {
	mu   sync.Mutex
	hits int
}

func (s *cloudServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits++
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, textReply("из облака"))
}

func (s *cloudServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits
}

const lanOnlyPolicySpec = `{
  "slots": [
    {"role": "orchestrator", "model": "lan/main", "budgetTokens": 1000}
  ],
  "data_policy": {"allow": ["lan"], "deny_cloud": true}
}`

// TestRunProjectPolicyRefusesUse checks the promise of the policy in the
// command loop: a project marked "только lan" refuses /use on a cloud model,
// records policy_denied, and the cloud server receives nothing.
func TestRunProjectPolicyRefusesUse(t *testing.T) {
	cloud := &cloudServer{}
	cloudSrv := httptest.NewServer(cloud)
	t.Cleanup(cloudSrv.Close)
	lanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, textReply("локально"))
	}))
	t.Cleanup(lanSrv.Close)

	spec := projectSpec(t, lanOnlyPolicySpec)
	input := strings.NewReader("/use openai/gpt-4o\n/policy\n/slots\n/events 30\n/quit\n")
	var out strings.Builder
	err := run(policySettings(t, lanSrv.URL, cloudSrv.URL), input, &out, options{project: spec})
	if err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"Не удалось выбрать модель",
		"политика данных",
		"Политика данных проекта",
		"интернет-инструменты: запрещены",
		"провайдер lan (локальный, разрешён политикой)",
		"policy_denied",
		"policy_project_start",
		"tool_or_provider=openai",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in output:\n%s", want, text)
		}
	}
	if cloud.count() != 0 {
		t.Errorf("the cloud server received %d requests, want 0", cloud.count())
	}
}

// TestRunProjectPolicyBlocksCloudFallback is the main check of the whole
// feature: a local project with a cloud fallback never lets the fallback run,
// so the fake cloud server receives zero requests — with an explicit policy
// and with the strictest default policy alike.
func TestRunProjectPolicyBlocksCloudFallback(t *testing.T) {
	for _, test := range []struct {
		name string
		spec string
	}{
		{"explicit lan-only policy", lanOnlyPolicySpec},
		{"strictest default policy", `{"slots":[{"role":"orchestrator","model":"lan/main","budgetTokens":1000}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			cloud := &cloudServer{}
			cloudSrv := httptest.NewServer(cloud)
			t.Cleanup(cloudSrv.Close)
			// The local provider fails every request with 503, so the only
			// way an answer could arrive is through the forbidden fallback.
			lanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "overloaded", http.StatusServiceUnavailable)
			}))
			t.Cleanup(lanSrv.Close)

			spec := projectSpec(t, test.spec)
			input := strings.NewReader("вопрос\n/events 30\n/quit\n")
			var out strings.Builder
			err := run(policySettings(t, lanSrv.URL, cloudSrv.URL), input, &out, options{project: spec})
			if err != nil {
				t.Fatal(err)
			}
			text := out.String()
			for _, want := range []string{
				"Ошибка запроса:",
				"503",
				"запрещён",
				"policy_denied",
				"tool_or_provider=openai",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in output:\n%s", want, text)
				}
			}
			if cloud.count() != 0 {
				t.Errorf("the cloud fallback ran: the server received %d requests, want 0", cloud.count())
			}
		})
	}
}
