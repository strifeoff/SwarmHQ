package folderpick

import "testing"

// TestParseChoiceSuccess checks that a chosen path comes back trimmed.
func TestParseChoiceSuccess(t *testing.T) {
	got, err := ParseChoice("/Users/you/projects/demo\n", "", false)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got != "/Users/you/projects/demo" {
		t.Errorf("path = %q", got)
	}
}

// TestParseChoiceCancellation checks that the user giving up is reported as an
// empty path and no error, by the -128 marker and by the words osascript uses.
func TestParseChoiceCancellation(t *testing.T) {
	for _, stderr := range []string{
		"execution error: User canceled. (-128)",
		"-128",
		"user canceled",
	} {
		got, err := ParseChoice("", stderr, true)
		if err != nil {
			t.Errorf("stderr %q: err = %v, want nil", stderr, err)
		}
		if got != "" {
			t.Errorf("stderr %q: path = %q, want empty", stderr, got)
		}
	}
}

// TestParseChoiceFailure checks that a real failure is reported as an error
// carrying the chooser's message, and an empty failure gets a default one.
func TestParseChoiceFailure(t *testing.T) {
	got, err := ParseChoice("", "osascript: no such file", true)
	if err == nil {
		t.Fatal("err = nil, want a failure")
	}
	if got != "" {
		t.Errorf("path = %q, want empty", got)
	}
	if err.Error() != "osascript: no such file" {
		t.Errorf("err = %q", err)
	}
	if _, err := ParseChoice("", "", true); err == nil {
		t.Error("empty failure: err = nil, want a default message")
	}
}
