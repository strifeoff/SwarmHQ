// Package mesh defines the bounded inference protocol between an Agentum
// installation and its gateway. No workspaces, commands or URLs travel in a job.
package mesh

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

// The gateway bounds inactivity independently of the client's role settings.
func StreamLimits() *core.RoleLimits {
	seconds := int(Lifetime / time.Second)
	return &core.RoleLimits{FirstTokenSec: seconds, IdleSec: seconds}
}

const (
	Prefix   = "Network/"
	MaxBody  = 8 << 20
	MaxReply = 16 << 20
	Lease    = 24 * time.Second
	Poll     = 18 * time.Second
	Lifetime = 10 * time.Minute
)

// ClaudeCodePrefix identifies the personal CLI on the remote node.
const ClaudeCodePrefix = "ClaudeCode/"

func ClaudeTarget(ref string) (node, model string, ok bool) {
	id, remote := strings.CutPrefix(ref, Prefix)
	node, model, split := strings.Cut(id, "/")
	return node, model, remote && split && strings.HasPrefix(model, ClaudeCodePrefix)
}

var Identifier = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$")

func ID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type Model struct {
	Cloud       bool    `json:"cloud,omitempty"`
	ID          string  `json:"id"` // provider/model, local to the node
	Specialty   string  `json:"specialty,omitempty"`
	Context     int     `json:"context,omitempty"`
	Tools       bool    `json:"tools"`
	Vision      bool    `json:"vision"`
	InputPrice  float64 `json:"inputPer1M,omitempty"`
	OutputPrice float64 `json:"outputPer1M,omitempty"`
}
type Node struct {
	Protocol  int        `json:"protocol,omitempty"`
	Resources *Resources `json:"resources,omitempty"`
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Models    []Model    `json:"models"`
	Limit     int        `json:"limit"`
	Busy      int        `json:"busy"`
	Online    bool       `json:"online"`
	Paused    bool       `json:"paused"`
	RTT       int64      `json:"rttMs"`
	Speed     float64    `json:"tokensPerSecond"`
	Completed int64      `json:"completed"`
	Tokens    int64      `json:"tokens"`
}

func (n Node) Validate() error {
	if n.Protocol < 0 || n.Protocol > 1 || n.Resources != nil && !n.Resources.Valid() {
		return errors.New("invalid worker capabilities")
	}
	if len(n.Models) > 128 || len(n.Name) > 96 || strings.TrimSpace(n.Name) == "" || n.Limit < 1 || n.Limit > 16 {
		return errors.New("invalid node limits or name")
	}
	seen := map[string]bool{}
	for _, m := range n.Models {
		p, id, ok := strings.Cut(m.ID, "/")
		if !ok || p == "" || id == "" || seen[m.ID] || len(m.ID) > 256 || strings.ContainsAny(m.ID, "\r\n\x00") || len(m.Specialty) > 240 || m.Context < 0 || m.Context > 10000000 || m.InputPrice < 0 || m.OutputPrice < 0 {
			return fmt.Errorf("invalid model or capabilities")
		}
		seen[m.ID] = true
	}
	return nil
}

type Hello struct {
	// Kept outside Node.Models so legacy gateways cannot publish restricted
	// models as group-wide offers. The ACL never enters a client catalog.
	Cloud   []CloudOffer `json:"cloud,omitempty"`
	Session string       `json:"session"`
	Node    Node         `json:"node"`
	Running []string     `json:"running"`
}
type CloudOffer struct {
	Model   Model    `json:"model"`
	Clients []string `json:"clients"`
}
type Ack struct {
	CloudAccess bool     `json:"cloudAccess,omitempty"`
	ID          string   `json:"id"`
	Cancel      []string `json:"cancel,omitempty"`
}
type Work struct {
	ClientID string  `json:"clientId,omitempty"`
	ID       string  `json:"id"`
	Request  Request `json:"request"`
}
type Packet struct {
	Seq    int                `json:"seq"`
	Events []core.StreamEvent `json:"events,omitempty"`
	Usage  *openai.Usage      `json:"usage,omitempty"`
	Done   bool               `json:"done,omitempty"`
	Error  string             `json:"error,omitempty"`
}

// Only OpenAI chat inputs are understood. Decode media into typed, inline
// parts so a remote requester cannot make a node fetch a URL or local file.
type Request struct {
	Model     string          `json:"model"`
	Messages  []Message       `json:"messages"`
	Tools     []core.ToolSpec `json:"tools,omitempty"`
	Stream    bool            `json:"stream"`
	Reasoning string          `json:"reasoning_effort,omitempty"`
	openai.Sampling
}
type Message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []core.ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

func (r Request) Decode() ([]core.Message, error) {
	if r.Model == "" || len(r.Messages) == 0 || len(r.Messages) > 4096 || len(r.Tools) > 128 || r.MaxTokens < 0 || r.MaxTokens > 131072 || r.MaxCompletionTokens < 0 || r.MaxCompletionTokens > 131072 {
		return nil, errors.New("invalid model, messages or limits")
	}
	for _, tool := range r.Tools {
		if tool.Type != "function" || tool.Function.Name == "" {
			return nil, errors.New("only function definitions are supported")
		}
	}
	out := make([]core.Message, 0, len(r.Messages))
	for _, m := range r.Messages {
		switch m.Role {
		case "user", "system", "assistant", "tool", "developer":
		default:
			return nil, errors.New("invalid message role")
		}
		row := core.Message{Role: m.Role, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID}
		if len(m.Content) > 0 && json.Unmarshal(m.Content, &row.Content) != nil {
			var parts []struct {
				Type  string
				Text  string
				Image struct{ URL string } `json:"image_url"`
			}
			if json.Unmarshal(m.Content, &parts) != nil {
				return nil, errors.New("invalid content")
			}
			for _, p := range parts {
				switch p.Type {
				case "text":
					row.Content += p.Text
				case "image_url":
					img := p.Image.URL
					if !strings.HasPrefix(img, "data:image/png;base64,") && !strings.HasPrefix(img, "data:image/jpeg;base64,") && !strings.HasPrefix(img, "data:image/webp;base64,") {
						return nil, errors.New("only embedded images are supported")
					}
					row.Images = append(row.Images, img)
				default:
					return nil, errors.New("invalid message part")
				}
			}
		}
		out = append(out, row)
	}
	return out, nil
}
