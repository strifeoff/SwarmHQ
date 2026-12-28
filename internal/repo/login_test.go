package repo

import (
	"context"
	"strings"
	"testing"
)

func TestDevicePrompt(t *testing.T) {
	var codes []string
	out := &loginOutput{limited: limited{limit: 16384}, prompt: func(code string) error {
		codes = append(codes, code)
		return nil
	}}
	for _, s := range []string{"ignored ABCD-1234\n", "! First copy your one-time co", "de: WXYZ-", "D42X\r", "\nOpen this URL to continue in your web browser: https://github.com/login/device\n", "one-time code: ABCD-1234\n"} {
		if _, err := out.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if len(codes) != 1 || codes[0] != "WXYZ-D42X" {
		t.Fatal("expected a single validated device prompt")
	}
}

func TestDevicePromptRejectsOtherOutput(t *testing.T) {
	for _, s := range []string{"one-time code: ABCD-1234\"\n", "password=ABCD-1234\n", "one-time code: ABCD-1234-excess\n", "one-time code: ABCD-1234\x00\n"} {
		out := &loginOutput{limited: limited{limit: 16384}, prompt: func(code string) error {
			if code != "" {
				t.Fatal("invalid code accepted")
			}
			return showDeviceCode(t.Context(), code)
		}}
		_, _ = out.Write([]byte(s + "https://github.com/login/device\n"))
		if out.err == nil {
			t.Fatal("missing device prompt should fail immediately")
		}
	}
}

func TestLoginDiagnostic(t *testing.T) {
	for input, want := range map[string]string{
		"git: 'credential-manager' is not a git command": "не найден",
		"user cancelled":           "отменён",
		"no such host":             "DNS",
		"certificate expired x509": "сертификат",
		"access_denied":            "отклонён",
		"unexpected error":         "не подтвердил",
	} {
		got := loginError(t.Context(), input+" PRIVATE-TEXT").Error()
		if !strings.Contains(got, want) || strings.Contains(got, "PRIVATE-TEXT") {
			t.Fatal("unexpected helper diagnostic", got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !strings.Contains(loginError(ctx, "").Error(), "истекло") {
		t.Fatal("no timeout indication")
	}
}
