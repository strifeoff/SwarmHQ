package policy

import (
	"context"
	"strings"
	"testing"
)

var testProviders = []ProviderInfo{
	{Name: "lan", Endpoint: "http://127.0.0.1:11434/v1", Local: true},
	{Name: "home-pc", Endpoint: "http://192.168.1.10:8080/v1", Local: true},
	{Name: "openai", Endpoint: "https://api.openai.com/v1", Local: false},
}

func TestIsLocalEndpoint(t *testing.T) {
	for _, test := range []struct {
		url  string
		want bool
	}{
		{"http://127.0.0.1:11434/v1", true},
		{"http://localhost:11434/v1", true},
		{"http://[::1]:8080/v1", true},
		{"http://10.0.0.5:80/v1", true},
		{"http://192.168.0.15:80/v1", true},
		{"http://172.16.5.5:80/v1", true},
		{"http://box.local:80/v1", true},
		{"https://api.openai.com/v1", false},
		{"http://8.8.8.8/v1", false},
		{"http://172.32.0.1/v1", false},
		{"", false},
		{":://broken", false},
	} {
		if got := IsLocalEndpoint(test.url); got != test.want {
			t.Errorf("IsLocalEndpoint(%q) = %v, want %v", test.url, got, test.want)
		}
	}
}

func TestDefaultPolicyIsStrictest(t *testing.T) {
	pol := Default(testProviders)
	if pol.AllowsProvider(testProviders[0]) != true {
		t.Error("the default policy refuses a local provider")
	}
	if pol.AllowsProvider(testProviders[2]) {
		t.Error("the default policy allows a cloud provider")
	}
	if pol.AllowsInternetTool() {
		t.Error("the default policy allows internet tools")
	}
	if err := pol.CheckProvider(testProviders[2]); err == nil || !strings.Contains(err.Error(), "openai") {
		t.Errorf("CheckProvider = %v, want a refusal naming openai", err)
	}
}

func TestResolveValidation(t *testing.T) {
	for _, test := range []struct {
		name string
		spec DataPolicy
		want string
	}{
		{"empty name", DataPolicy{Allow: []string{"  "}}, "empty provider name"},
		{"unknown provider", DataPolicy{Allow: []string{"nosuch"}}, `unknown provider "nosuch"`},
		{"deny_cloud vs cloud", DataPolicy{Allow: []string{"openai"}, DenyCloud: true}, "deny_cloud forbids"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := test.spec.Resolve(testProviders)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Resolve error = %v, want it to contain %q", err, test.want)
			}
		})
	}
}

func TestResolveExplicitAllow(t *testing.T) {
	pol, err := (&DataPolicy{Allow: []string{"lan"}, AllowProviders: []string{"openai"}}).Resolve(testProviders)
	if err != nil {
		t.Fatal(err)
	}
	if !pol.AllowsProvider(testProviders[2]) {
		t.Error("an explicitly allowed cloud provider is refused")
	}
	if !pol.AllowsProvider(testProviders[1]) {
		t.Error("a local provider is refused without being named")
	}
	if pol.AllowsInternetTool() {
		t.Error("internet tools are allowed without the explicit mark")
	}
	if got := pol.Describe(); !strings.Contains(got, "lan, openai") || !strings.Contains(got, "интернет-инструменты: запрещены") {
		t.Errorf("Describe = %q", got)
	}
}

func TestNilSectionResolvesToDefault(t *testing.T) {
	var spec *DataPolicy
	pol, err := spec.Resolve(testProviders)
	if err != nil {
		t.Fatal(err)
	}
	if pol.AllowsProvider(testProviders[2]) || pol.AllowsInternetTool() {
		t.Error("a nil section was not resolved to the strictest policy")
	}
}

func TestSubsumes(t *testing.T) {
	parent, err := (&DataPolicy{Allow: []string{"lan"}}).Resolve(testProviders)
	if err != nil {
		t.Fatal(err)
	}
	// Narrowing is fine.
	narrow, err := (&DataPolicy{Allow: []string{"lan"}}).Resolve(testProviders)
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Subsumes(narrow); err != nil {
		t.Errorf("a narrowing policy was refused: %v", err)
	}
	// Widening the provider list is not.
	wide, err := (&DataPolicy{Allow: []string{"openai"}}).Resolve(testProviders)
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Subsumes(wide); err == nil || !strings.Contains(err.Error(), "openai") {
		t.Errorf("Subsumes = %v, want a refusal naming openai", err)
	}
	// Widening to internet tools is not.
	internet, err := (&DataPolicy{AllowInternetTools: true}).Resolve(testProviders)
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Subsumes(internet); err == nil || !strings.Contains(err.Error(), "интернет-инструменты") {
		t.Errorf("Subsumes = %v, want a refusal about internet tools", err)
	}
	// A nil child inherits everything and is always fine.
	if err := parent.Subsumes(nil); err != nil {
		t.Errorf("a nil child was refused: %v", err)
	}
}

func TestFallbackCheckContext(t *testing.T) {
	if FallbackCheckFrom(context.Background()) != nil {
		t.Error("a bare context carries a fallback check")
	}
	var seen ProviderInfo
	check := WithFallbackCheck(context.Background(), func(info ProviderInfo) error {
		seen = info
		return nil
	})
	got := FallbackCheckFrom(check)
	if got == nil {
		t.Fatal("the check did not survive the context")
	}
	if err := got(testProviders[0]); err != nil {
		t.Fatal(err)
	}
	if seen.Name != "lan" {
		t.Errorf("the check saw %+v", seen)
	}
}

func TestProvidersSnapshot(t *testing.T) {
	pol, err := (&DataPolicy{}).Resolve(testProviders)
	if err != nil {
		t.Fatal(err)
	}
	got := pol.Providers()
	if len(got) != len(testProviders) || got[0].Name != "lan" || got[2].Name != "openai" {
		t.Errorf("Providers = %+v", got)
	}
}
