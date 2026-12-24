//go:build linux

package notify

// The Linux mapping: notifications through notify-send (the freedesktop
// standard), the sound through paplay with a stock file when the player and
// the file are there; a missing sound never blocks the notification.

// notifyArgs maps a notification to a notify-send invocation.
func notifyArgs(title, body string) (string, []string, bool) {
	return "notify-send", []string{"Agentum", title + "\n" + body}, true
}

// soundArgs maps the sound of one event to paplay with the stock file of that
// event; a missing file never blocks the notification, paplay just fails.
func soundArgs(event string) (string, []string, bool) {
	name, ok := linuxSounds[event]
	if !ok {
		name = "complete.oga"
	}
	return "paplay", []string{"/usr/share/sounds/freedesktop/stereo/" + name}, true
}

// linuxSounds is the per-event freedesktop sound map.
var linuxSounds = map[string]string{
	EventTaskDone:  "complete.oga",
	EventTaskFail:  "dialog-error.oga",
	EventQuestion:  "bell.oga",
	EventBudget:    "dialog-warning.oga",
	EventPolicy:    "ringtone.oga",
	EventCancelled: "message.oga",
}
