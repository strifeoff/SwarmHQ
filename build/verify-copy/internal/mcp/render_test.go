package mcp

import (
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// TestRenderResult covers what a server may answer: text, images, embedded
// resources, structured content, and nothing at all.
func TestRenderResult(t *testing.T) {
	if _, err := renderResult(nil); err == nil {
		t.Fatal("nil-результат должен быть ошибкой")
	}
	if got, err := renderResult(mcp.NewToolResultText("")); err != nil || got != "(пустой ответ)" {
		t.Fatalf("пустой ответ = %q, %v", got, err)
	}
	if got, err := renderResult(mcp.NewToolResultText("привет")); err != nil || got != "привет" {
		t.Fatalf("текст = %q, %v", got, err)
	}

	// Several text blocks are joined.
	multi := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.TextContent{Type: "text", Text: "первое"},
		mcp.TextContent{Type: "text", Text: "второе"},
	}}
	if got, _ := renderResult(multi); got != "первое\nвторое" {
		t.Fatalf("несколько блоков = %q", got)
	}
	// An image is named instead of being dumped as base64.
	image := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.ImageContent{Type: "image", MIMEType: "image/png", Data: "AAA"},
	}}
	if got, _ := renderResult(image); got != "[изображение image/png]" {
		t.Fatalf("изображение = %q", got)
	}
	audio := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.AudioContent{Type: "audio", MIMEType: "audio/wav"},
	}}
	if got, _ := renderResult(audio); got != "[аудио audio/wav]" {
		t.Fatalf("аудио = %q", got)
	}
	// A resource link is named by its address.
	link := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.ResourceLink{Type: "resource_link", URI: "file:///tmp/a.txt", Name: "a"},
	}}
	if got, _ := renderResult(link); got != "[ресурс file:///tmp/a.txt]" {
		t.Fatalf("ссылка = %q", got)
	}
	// An embedded text resource is named by its address too.
	embedded := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.EmbeddedResource{Type: "resource", Resource: mcp.TextResourceContents{URI: "file:///tmp/b.txt"}},
	}}
	if got, _ := renderResult(embedded); got != "[ресурс file:///tmp/b.txt]" {
		t.Fatalf("встроенный ресурс = %q", got)
	}
	// Structured content is used when there is no text.
	structured := &mcp.CallToolResult{StructuredContent: map[string]any{"a": 1}}
	if got, _ := renderResult(structured); got != `{"a":1}` {
		t.Fatalf("структура = %q", got)
	}
	// A block whose payload the client does not know does not break the answer.
	// A pointer to a text block is a shape the SDK can produce, and it is read.
	pointer := &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Type: "text", Text: "по указателю"},
	}}
	if got, _ := renderResult(pointer); got != "по указателю" {
		t.Fatalf("указатель на текст = %q", got)
	}
	// An empty embedded resource is named without an address.
	empty := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.EmbeddedResource{Type: "resource"},
	}}
	if got, _ := renderResult(empty); got != "[ресурс (без адреса)]" {
		t.Fatalf("ресурс без адреса = %q", got)
	}
}
