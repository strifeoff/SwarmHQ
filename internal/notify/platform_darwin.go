//go:build darwin

package notify

// The macOS mapping: notifications through AppleScript, the sound through
// afplay playing one of the system sounds, which plays even while the
// interface window has the focus.

import (
	"fmt"
	"strings"
)

// notifyArgs maps a notification to an AppleScript display command. The texts
// are flattened to one line and quoted the AppleScript way.
func notifyArgs(title, body string) (string, []string, bool) {
	script := fmt.Sprintf("display notification %s with title %s",
		appleScriptString(body), appleScriptString(title))
	return "osascript", []string{"-e", script}, true
}

// soundArgs maps the sound of one event to afplay with the system sound of
// that event; every macOS ships all of them. An unknown event falls back to
// the Glass sound.
func soundArgs(event string) (string, []string, bool) {
	name, ok := darwinSounds[event]
	if !ok {
		name = "Glass.aiff"
	}
	return "afplay", []string{"/System/Library/Sounds/" + name}, true
}

// darwinSounds is the per-event system sound map: a bright one for success, a
// low one for failure, a ping for questions, and distinct ones for the rest.
var darwinSounds = map[string]string{
	EventTaskDone:  "Hero.aiff",
	EventTaskFail:  "Basso.aiff",
	EventQuestion:  "Ping.aiff",
	EventBudget:    "Funk.aiff",
	EventPolicy:    "Sosumi.aiff",
	EventCancelled: "Tink.aiff",
}

// appleScriptString quotes one text as an AppleScript string literal: newlines
// become spaces, quotes and backslashes are escaped.
func appleScriptString(text string) string {
	text = strings.NewReplacer("\r", " ", "\n", " ").Replace(text)
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text)
	return `"` + escaped + `"`
}
