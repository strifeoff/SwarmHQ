package main

// This file holds the conversation memory of the interface: the history of
// every slot is picked up from the state directory of the contour at the start
// and saved back after every finished task, so a restart continues the
// conversations instead of beginning them anew. The shape follows the project
// state of the CLI: the same session files, the same model-and-workspace
// check before a history is picked up.

import (
	"fmt"
	"io"

	"agentum/internal/orchestr"
	"agentum/internal/state"
)

// restoreSessions picks up the saved history of every slot of the contour
// whose model and workspace still match the saved one. A missing, broken, or
// mismatched session leaves the slot fresh: a conversation continues under the
// settings it began under, never under other ones.
func restoreSessions(project *orchestr.Project, root, contour string, out io.Writer) {
	if project == nil || root == "" {
		return
	}
	for _, role := range project.Roles() {
		slot, ok := project.Slot(role)
		if !ok {
			continue
		}
		sess, err := state.LoadSession(root, contour, role)
		if err != nil {
			continue // missing or unreadable: the slot starts fresh
		}
		if sess.Model != slot.Model() || sess.Workspace != slot.Workspace().String() {
			continue // the session was held under other settings
		}
		slot.RestoreHistory(sess.History)
		fmt.Fprintf(out, "Слот «%s»: подхвачена сохранённая сессия (%d сообщ.).\n", role, len(sess.History))
	}
}

// saveSession writes the history of one slot into its file of the state
// directory. It runs on the slot goroutine right after the slot's task settled,
// which is the only moment its session is quiescent.
func saveSession(project *orchestr.Project, root, contour, role string) {
	if project == nil || root == "" {
		return
	}
	slot, ok := project.Slot(role)
	if !ok {
		return
	}
	_ = state.SaveSession(root, contour, role, slot.Model(), slot.Workspace().String(), slot.History())
}
