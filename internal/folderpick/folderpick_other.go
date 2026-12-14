//go:build !darwin

package folderpick

// PickFolder reports that the folder chooser is unavailable off macOS; the
// interface keeps its manual path field.
func PickFolder() (string, error) {
	return "", ErrUnsupported
}
