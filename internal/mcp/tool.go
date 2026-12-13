package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/mark3labs/mcp-go/mcp"
)

// ToolPrefix is put in front of every tool name, so a tool that came from a
// server is told apart from a built-in one.
const ToolPrefix = "mcp"

// ToolName is the name a server tool is offered under: "mcp_<server>_<tool>".
// Names that an OpenAI-compatible API would not accept are cleaned up, because
// core rejects a tool whose name does not match its pattern.
func ToolName(server, tool string) string {
	return clean(ToolPrefix + "_" + server + "_" + tool)
}

// namePattern accepts the identifiers OpenAI-compatible APIs allow in a function
// name: letters, digits, underscore and hyphen, up to 64 characters.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// transliteration maps the Cyrillic letters to Latin ones. A server is often
// named in the language the user speaks, and without this every letter would
// become an underscore, leaving names like "mcp_________echo" that say nothing
// and collide with each other.
var transliteration = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "yo",
	'ж': "zh", 'з': "z", 'и': "i", 'й': "j", 'к': "k", 'л': "l", 'м': "m",
	'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u",
	'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch",
	'ъ': "ie", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
	'ў': "v", 'ј': "j", 'њ': "nj", 'ћ': "c", 'џ': "dz", 'ђ': "dj",
	'ѐ': "e", 'ѓ': "g", 'і': "i", 'ї': "i", 'є': "ye",
}

// clean makes an arbitrary name fit the pattern the model APIs accept: Cyrillic
// letters are transliterated, anything else becomes an underscore, and the result
// is capped at 64 characters. Two names that differ only in the characters they
// lose can still meet, so Pool reports a clash instead of dropping a tool.
func clean(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			mapped, ok := transliteration[r]
			if !ok {
				b.WriteByte('_')
				continue
			}
			if mapped == "" {
				// A soft sign carries no sound of its own.
				continue
			}
			if unicode.IsUpper(r) {
				mapped = strings.ToUpper(mapped[:1]) + mapped[1:]
			}
			b.WriteString(mapped)
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	if out == "" {
		out = "tool"
	}
	return out
}

// tool wraps one tool of one server as a core.Tool. The parameter schema is
// passed to the model as the server described it, and a call goes to the server
// through the client, which may have to start the process first.
type tool struct {
	server string
	tool   mcp.Tool
	call   func(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error)
}

// Name returns the name the model sees.
func (t *tool) Name() string { return ToolName(t.server, t.tool.Name) }

// Description returns what the server says the tool does.
func (t *tool) Description() string { return t.tool.Description }

// Parameters returns the JSON Schema of the tool as the server sent it. The
// schema goes through the SDK's own marshaller, so an empty argument list still
// declares a schema instead of an absent one. A server that describes its
// arguments with keywords outside the typed schema loses those keywords, because
// the SDK reads a tool list into typed fields.
func (t *tool) Parameters() map[string]any {
	out := map[string]any{"type": "object"}
	encoded, err := json.Marshal(t.tool.InputSchema)
	if err != nil {
		return out
	}
	var schema map[string]any
	if err := json.Unmarshal(encoded, &schema); err != nil || len(schema) == 0 {
		return out
	}
	// A server that does not declare a type still has to describe an object, and
	// an empty type would make the model APIs reject the tool.
	if kind, ok := schema["type"].(string); !ok || kind == "" {
		schema["type"] = "object"
	}
	if _, ok := schema["properties"]; !ok {
		schema["properties"] = map[string]any{}
	}
	return schema
}

// Internet reports that a tool of an MCP server may reach the network: the
// server is a separate program and its connections are not visible here. The
// data policy of a project checks this before the tool runs.
func (t *tool) Internet() bool { return true }

// Run calls the tool on the server and returns its answer as text. A result the
// server marked as an error becomes an error of the tool, so the model reads it
// as a failure and can react instead of treating it as an answer.
func (t *tool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if t.call == nil {
		return "", errors.New("вызов инструмента недоступен")
	}
	var arguments map[string]any
	trimmed := strings.TrimSpace(string(args))
	if trimmed != "" && trimmed != "{}" {
		if err := json.Unmarshal([]byte(trimmed), &arguments); err != nil {
			return "", fmt.Errorf("аргументы не разобраны: %w", err)
		}
	}
	if arguments == nil {
		arguments = map[string]any{}
	}
	result, err := t.call(ctx, t.tool.Name, arguments)
	if err != nil {
		return "", err
	}
	text, renderErr := renderResult(result)
	if renderErr != nil {
		return "", renderErr
	}
	if result != nil && result.IsError {
		return "", errors.New(text)
	}
	return text, nil
}

// resourceURI names the resource an embedded result carries.
func resourceURI(contents mcp.ResourceContents) string {
	switch typed := contents.(type) {
	case mcp.TextResourceContents:
		return typed.URI
	case *mcp.TextResourceContents:
		if typed != nil {
			return typed.URI
		}
	case mcp.BlobResourceContents:
		return typed.URI
	case *mcp.BlobResourceContents:
		if typed != nil {
			return typed.URI
		}
	}
	return "(без адреса)"
}

// renderResult turns what a server answered into the text the model reads. Text
// blocks are joined; anything else is named, so the model knows the tool returned
// something it cannot use directly.
func renderResult(result *mcp.CallToolResult) (string, error) {
	if result == nil {
		return "", errors.New("сервер не вернул результат")
	}
	var parts []string
	for _, block := range result.Content {
		switch content := block.(type) {
		case mcp.TextContent:
			parts = append(parts, content.Text)
		case *mcp.TextContent:
			if content != nil {
				parts = append(parts, content.Text)
			}
		case mcp.ImageContent:
			parts = append(parts, fmt.Sprintf("[изображение %s]", content.MIMEType))
		case *mcp.ImageContent:
			if content != nil {
				parts = append(parts, fmt.Sprintf("[изображение %s]", content.MIMEType))
			}
		case mcp.AudioContent:
			parts = append(parts, fmt.Sprintf("[аудио %s]", content.MIMEType))
		case mcp.EmbeddedResource:
			parts = append(parts, fmt.Sprintf("[ресурс %s]", resourceURI(content.Resource)))
		case *mcp.EmbeddedResource:
			if content != nil {
				parts = append(parts, fmt.Sprintf("[ресурс %s]", resourceURI(content.Resource)))
			}
		case mcp.ResourceLink:
			parts = append(parts, fmt.Sprintf("[ресурс %s]", content.URI))
		default:
			parts = append(parts, "[нет текстового содержимого]")
		}
	}
	text := strings.Join(parts, "\n")
	if result.StructuredContent != nil && text == "" {
		encoded, err := json.Marshal(result.StructuredContent)
		if err == nil {
			text = string(encoded)
		}
	}
	if text == "" {
		return "(пустой ответ)", nil
	}
	return text, nil
}
