//go:build !windows

package network

import (
	"agentum/internal/mesh"
	"context"
	"encoding/base64"
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

// Send the value on stdin so command arguments never contain credentials.
func sealPair(ctx context.Context, b []byte) (string, error) {
	id := mesh.ID()
	data := base64.RawStdEncoding.EncodeToString(b)
	cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label=Agentum Network", "agentum-network", id)
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(ctx, "/usr/bin/security", "-i")
		data = "add-generic-password -s Agentum.Network -a " + id + " -w " + data + "\n"
	}
	cmd.Stdin = strings.NewReader(data)
	if err := cmd.Run(); err != nil {
		return "", err
	}
	result, err := unsealPair(ctx, id)
	if err != nil || string(result) != string(b) {
		return "", errors.New("keychain unavailable")
	}
	return id, nil
}

func unsealPair(ctx context.Context, id string) ([]byte, error) {
	if !mesh.Identifier.MatchString(id) {
		return nil, errors.New("invalid keychain entry")
	}
	cmd := exec.CommandContext(ctx, "secret-tool", "lookup", "agentum-network", id)
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", "Agentum.Network", "-a", id, "-w")
	}
	data, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(data)))
}
