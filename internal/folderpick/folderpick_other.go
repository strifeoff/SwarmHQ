//go:build !darwin && !windows

package folderpick

// PickFolder reports that the folder chooser is unavailable here. The
// interface keeps its manual path field.
func PickFolder() (string, error) {
	return "", ErrUnsupported
}
