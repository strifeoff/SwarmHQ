package main

// This file implements the /mcp command: it shows the configured MCP servers,
// their state, and the tools they offer, and it explains a server that cannot be
// started in words a user can act on.

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"agentum/internal/mcp"
)

// mcpListTimeout bounds the /mcp command: a server that hangs must not hold the
// prompt up forever.
const mcpListTimeout = 15 * time.Second

// mcpCommand prints the servers and their tools. A server that has not been
// started yet is started here, because the tools of an unstarted server are not
// known and the user asked to see them.
func mcpCommand(pool *mcp.Pool, out io.Writer) {
	if pool.Empty() {
		fmt.Fprintln(out, "MCP-серверы не настроены. Добавьте секцию «mcpServers» в settings.json.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), mcpListTimeout)
	defer cancel()

	// Asking for the tools starts the servers that are not running yet, so the
	// list below shows what the model would actually be offered.
	_ = pool.Tools(ctx, nil)

	for _, status := range pool.Status() {
		state := status.State.String()
		if status.Restarts > 0 {
			state += fmt.Sprintf(", перезапусков: %d", status.Restarts)
		}
		fmt.Fprintf(out, "Сервер «%s» — %s · %s\n", status.Name, state, status.Command)
		if status.Error != nil {
			fmt.Fprintf(out, "  Причина: %v\n", status.Error)
			continue
		}
		if len(status.Tools) == 0 {
			fmt.Fprintln(out, "  Инструментов нет.")
			continue
		}
		fmt.Fprintf(out, "  Инструменты: %s\n", strings.Join(status.Tools, ", "))
	}
}

// explainMCPErrors turns the failures of the pool into lines a user can act on:
// a program that is not installed is worth a different advice than one that dies
// on start-up.
func explainMCPErrors(err error, out io.Writer) {
	if err == nil {
		return
	}
	fmt.Fprintln(out, "Не удалось подключить MCP-серверы:")
	for _, line := range strings.Split(err.Error(), "; ") {
		if line = strings.TrimSpace(line); line != "" {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
	fmt.Fprintln(out, "Проверьте, что программа из command установлена и запускается; список серверов — /mcp.")
}
