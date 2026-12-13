package core

// This file defines the artifact contract between capability tools and the
// orchestrator: a tool that wrote a file names it on a result line that starts
// with ArtifactMarker, and the orchestrator records every such line as an
// artifact of the task that is running.

import "strings"

// ArtifactMarker prefixes a result line that names a file the tool wrote.
const ArtifactMarker = "артефакт: "

// ExtractArtifacts returns the paths named on the marker lines of a tool
// result, in order and without duplicates.
func ExtractArtifacts(out string) []string {
	var paths []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, ArtifactMarker) {
			continue
		}
		path := strings.TrimSpace(strings.TrimPrefix(line, ArtifactMarker))
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
	}
	return paths
}
