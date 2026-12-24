package uiserver

// This file carries the file attachments of a chat question: the wire shape,
// the validation the server runs before a task is queued, and the fold of the
// good ones into the images of the task and the text of the prompt. The data
// URLs are large; none of them is ever written to the journal or a log.

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// Attachment limits. The 8 MiB per file matches what the interface enforces
// and the Caddy request_body max_size in front of a network deployment; the
// server re-checks every rule, because the proxy is not on the local path.
const (
	// maxAttachmentBytes is the per-file limit, 8 MiB of the data URL itself.
	maxAttachmentBytes = 8 << 20
	// maxAttachmentsTotal is the limit over all files of one question, 16 MiB.
	maxAttachmentsTotal = 16 << 20
	// maxAttachments counts how many files one question may carry.
	maxAttachments = 3
	// maxAttachmentTextBytes is what a decoded text file may add to the
	// question: 64 KiB, the same bound maxPrompt puts on the prompt itself.
	maxAttachmentTextBytes = 64 << 10
)

// Attachment is one file of the attachments field of POST /api/chat. Data is
// the whole data URL "data:<mime>;base64,...", as the interface sends it.
type Attachment struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
	Data string `json:"data"`
}

// Attachment kinds the chat accepts. Every other MIME type is refused with a
// clear message instead of reaching the model half-understood.
var attachmentKinds = map[string]string{
	"image/png":        "image",
	"image/jpeg":       "image",
	"image/webp":       "image",
	"image/gif":        "image",
	"text/plain":       "text",
	"text/markdown":    "text",
	"application/json": "text",
	"text/csv":         "text",
	"application/pdf":  "pdf",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": "docx",
	"application/vnd.oasis.opendocument.text":                                 "odt",
}

// AttachmentWarning is one refusal the caller hears: the question still runs
// without the file, and the warning says why it was left out.
type AttachmentWarning struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// imageAttachment is one accepted image on its way to the slot: the data URL
// ready for Message.Images.
type imageAttachment struct {
	Name string
	URL  string
}

// prepared is the result of one good question: the prompt with the text files
// folded in, the images, and the warnings for the files left out.
type prepared struct {
	prompt   string
	images   []imageAttachment
	warnings []AttachmentWarning
}

// sanitizeAttachmentName keeps the name short and safe to print: the slashes
// of a path the browser may send are dropped, the control characters never
// reach the prompt.
func sanitizeAttachmentName(name string) string {
	name = strings.NewReplacer("/", "_", "\\", "_", "\n", " ", "\r", " ").Replace(strings.TrimSpace(name))
	runes := []rune(name)
	if len(runes) > 120 {
		runes = runes[:120]
	}
	return string(runes)
}

// prepareAttachments validates the attachments of one question. Every file is
// checked before any of them is accepted: the size, the MIME type against the
// allow list, the data URL prefix, and the base64 itself. The images come out
// as data URLs for Message.Images; the text files are folded into the prompt
// under a "--- Файл: имя ---" frame. A refused file never fails the question:
// it lands in warnings and the rest goes on.
func prepareAttachments(in []Attachment) (prepared, error) {
	return prepareQuestion("", in)
}

func prepareQuestion(question string, in []Attachment) (prepared, error) {
	out := prepared{prompt: question}
	if len(in) > maxAttachments {
		return out, fmt.Errorf("вложений не больше %d, получено %d", maxAttachments, len(in))
	}
	total := 0
	for _, a := range in {
		name := sanitizeAttachmentName(a.Name)
		if name == "" {
			name = "вложение"
		}
		warn := func(format string, args ...any) {
			out.warnings = append(out.warnings, AttachmentWarning{Name: name, Message: fmt.Sprintf(format, args...)})
		}
		kind, known := attachmentKinds[a.Mime]
		if !known {
			warn("этот тип файла не поддерживается: %s", name)
			continue
		}
		prefix := "data:" + a.Mime + ";base64,"
		if !strings.HasPrefix(a.Data, prefix) {
			warn("«%s»: данные не data URL типа %s", name, a.Mime)
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(a.Data, prefix))
		if err != nil {
			warn("«%s»: повреждённые данные файла", name)
			continue
		}
		// The limit weighs the data URL the server received, the same measure
		// the interface enforces on the file before it sends; one file is only
		// counted once it is known good, so the total stays honest.
		if len(a.Data) > maxAttachmentBytes {
			warn("«%s» больше 8 МиБ и не приложен", name)
			continue
		}
		total += len(a.Data)
		if total > maxAttachmentsTotal {
			return prepared{}, fmt.Errorf("суммарный объём вложений больше 16 МиБ")
		}
		switch kind {
		case "image":
			// A GIF cannot travel through the mesh nodes, which carry only
			// png, jpeg and webp; the slot warns about it instead of failing a
			// remote run.
			if a.Mime == "image/gif" {
				warn("«%s»: gif не передаётся сетевым узлом, модель на удалённом ПК его не увидит", name)
			}
			out.images = append(out.images, imageAttachment{Name: name, URL: a.Data})
		default:
			if kind == "text" && len(raw) > maxAttachmentTextBytes {
				warn("«%s»: текст больше 64 КиБ и не приложен", name)
				continue
			}
			var text string
			if kind == "text" {
				text = strings.ToValidUTF8(string(raw), "\uFFFD")
			} else {
				text, err = documentText(kind, raw)
				if err != nil {
					warn("«%s»: %s", name, err.Error())
					continue
				}
			}
			block := "\n\n--- Файл: " + name + " ---\n" + text
			if len(out.prompt)+len(block) > maxPrompt {
				warn("«%s»: вопрос вместе с этим файлом слишком длинный, файл не приложен", name)
				continue
			}
			out.prompt += block
		}
	}
	return out, nil
}

// imageURLs turns the accepted images into the data URL slice Message.Images
// carries to the model.
func (p prepared) imageURLs() []string {
	if len(p.images) == 0 {
		return nil
	}
	urls := make([]string, 0, len(p.images))
	for _, img := range p.images {
		urls = append(urls, img.URL)
	}
	return urls
}
