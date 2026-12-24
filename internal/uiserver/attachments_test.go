package uiserver

// The attachments of a chat question: the validation table, the fold into the
// prompt and the images, and the endpoint end to end — the data URL of a
// picture reaching the provider as content parts of the user message.

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"agentum/internal/core"
)

// bigDataURL encodes rawBytes bytes. Limits include the prefix and base64.
func bigDataURL(mime string, rawBytes int) Attachment {
	data := dataURL(mime, []byte(strings.Repeat("x", rawBytes)))
	return Attachment{Name: "big." + mime[6:], Mime: mime, Size: int64(len(data)), Data: data}
}

// dataURL builds the attachment shape the interface sends: a data URL of the
// given MIME type over the given bytes.
func dataURL(mime string, raw []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

// TestPrepareAttachmentValidation walks the refusal table: every bad file is
// a warning that names it, and the good ones of the same batch still go on.
func TestPrepareAttachmentValidation(t *testing.T) {
	good := Attachment{Name: "ок.png", Mime: "image/png", Size: 4, Data: dataURL("image/png", []byte("png!"))}
	fixed := []struct {
		name string
		in   []Attachment
		want string
	}{
		{"неподдерживаемый mime", []Attachment{{Name: "x.exe", Mime: "application/x-msdownload", Data: dataURL("application/x-msdownload", []byte("MZ"))}}, "не поддерживается"},
		{"битый base64", []Attachment{{Name: "x.png", Mime: "image/png", Data: "data:image/png;base64,@@@not-base64@@@"}}, "повреждённые"},
		{"чужой data url", []Attachment{{Name: "x.png", Mime: "image/png", Data: "data:image/jpeg;base64,AAAA"}}, "не data URL"},
		{"текст больше 64 КиБ", []Attachment{{Name: "big.txt", Mime: "text/plain", Size: 70 << 10, Data: dataURL("text/plain", []byte(strings.Repeat("x", 70<<10)))}}, "больше 64 КиБ"},
		{"картинка больше 8 МиБ", []Attachment{bigDataURL("image/png", 7<<20)}, "больше 8 МиБ"},
	}
	for _, test := range fixed {
		t.Run(test.name, func(t *testing.T) {
			out, err := prepareAttachments(test.in)
			if err != nil {
				t.Fatalf("a refused file must be a warning, not a failure: %v", err)
			}
			if len(out.warnings) != 1 || !strings.Contains(out.warnings[0].Message, test.want) {
				t.Errorf("warnings = %+v, want one about %q", out.warnings, test.want)
			}
			if len(out.images) != 0 || out.prompt != "" {
				t.Errorf("refused file leaked through: %d images, %d text bytes", len(out.images), len(out.prompt))
			}
		})
	}
	// A batch with one bad file keeps the good one.
	out, err := prepareAttachments([]Attachment{
		{Name: "нет.exe", Mime: "application/x-msdownload", Data: "data:,"},
		good,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.warnings) != 1 || len(out.images) != 1 || out.images[0].Name != "ок.png" {
		t.Errorf("out = %+v, want the good image kept beside the warning", out)
	}
}

// TestPrepareAttachmentLimits checks the hard failures: more than three files
// and more than 16 MiB in total are errors of the whole question.
func TestPrepareAttachmentLimits(t *testing.T) {
	small := Attachment{Name: "a.png", Mime: "image/png", Size: 4, Data: dataURL("image/png", []byte("png!"))}
	many := []Attachment{small, small, small, small}
	if _, err := prepareAttachments(many); err == nil || !strings.Contains(err.Error(), "не больше 3") {
		t.Errorf("err = %v, want the count refusal", err)
	}
	// Each encoded file fits the single-file limit, together they exceed 16 MiB.
	big := bigDataURL("image/png", 5<<20)
	if _, err := prepareAttachments([]Attachment{big, big, big}); err == nil || !strings.Contains(err.Error(), "16 МиБ") {
		t.Errorf("err = %v, want the total refusal", err)
	}
}

// TestPrepareAttachmentTextFoldsIntoPrompt checks the text kinds: the decoded
// file joins the prompt under its frame, and no image is produced.
func TestPrepareAttachmentTextFoldsIntoPrompt(t *testing.T) {
	out, err := prepareAttachments([]Attachment{
		{Name: "заметка.md", Mime: "text/markdown", Size: 13, Data: dataURL("text/markdown", []byte("# заголовок"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.images) != 0 {
		t.Errorf("a text file produced an image: %+v", out.images)
	}
	if !strings.Contains(out.prompt, "--- Файл: заметка.md ---") || !strings.Contains(out.prompt, "# заголовок") {
		t.Errorf("prompt = %q, want the framed text", out.prompt)
	}
	// The gif warns about the mesh: a remote node carries only png, jpeg and
	// webp, and the interface must hear it before the run.
	out, err = prepareAttachments([]Attachment{
		{Name: "анимация.gif", Mime: "image/gif", Size: 3, Data: dataURL("image/gif", []byte("GIF"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.images) != 1 || len(out.warnings) != 1 || !strings.Contains(out.warnings[0].Message, "gif") {
		t.Errorf("out = %+v, want the gif kept with a warning", out)
	}
}

func TestQuestionBudgetAndImageOnly(t *testing.T) {
	q := strings.Repeat("q", maxPrompt)
	got, err := prepareQuestion(q, []Attachment{{Name: "note.txt", Mime: "text/plain", Data: dataURL("text/plain", []byte("note"))}})
	if err != nil || got.prompt != q || len(got.warnings) != 1 {
		t.Fatal("combined size check", err)
	}
	f := newFixture(t, nil, nil).withReplies(textEvents("ok"))
	code, _ := f.post(t, "/api/chat", map[string]any{"slot": "chat", "attachments": []Attachment{{Name: "img.png", Mime: "image/png", Data: dataURL("image/png", []byte("png"))}}})
	if code != 200 || f.provider.count() != 1 || len(f.provider.requests[0].Messages[0].Images) != 1 {
		t.Error("image-only request lost")
	}
}

// TestChatCarriesImages walks one question with a picture over the endpoint:
// the data URL reaches the provider as the images of the user message.
func TestChatCarriesImages(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(textEvents("вижу картинку"))
	png := dataURL("image/png", []byte("png-data"))
	status, body := f.post(t, "/api/chat", map[string]any{
		"slot":   "chat",
		"prompt": "что на картинке",
		"attachments": []map[string]any{
			{"name": "photo.png", "mime": "image/png", "size": len("png-data"), "data": png},
		},
	})
	if status != 200 {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	frames := parseSSE(t, body)
	done, ok := find(frames, "done")
	if !ok || done.data["result"] != "вижу картинку" {
		t.Fatalf("frames = %+v, want the answer done", frames)
	}
	if len(f.provider.requests) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(f.provider.requests))
	}
	got := f.provider.requests[0].Messages
	if len(got) == 0 || got[0].Role != "user" {
		t.Fatalf("messages = %+v, want the user question first", got)
	}
	if len(got[0].Images) != 1 || got[0].Images[0] != png {
		t.Errorf("images = %+v, want the one data URL", got[0].Images)
	}
}

// TestChatAttachmentTextReachesTheModel checks the text kind end to end: the
// decoded file rides the prompt the provider receives.
func TestChatAttachmentTextReachesTheModel(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(textEvents("прочитал"))
	text := "секретный план: пункт 1"
	status, body := f.post(t, "/api/chat", map[string]any{
		"slot":   "chat",
		"prompt": "что в файле",
		"attachments": []map[string]any{
			{"name": "план.txt", "mime": "text/plain", "size": len(text), "data": dataURL("text/plain", []byte(text))},
		},
	})
	if status != 200 {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	got := f.provider.requests[0].Messages[0]
	if !strings.HasPrefix(got.Content, "что в файле\n\n--- Файл: план.txt ---") || !strings.Contains(got.Content, text) {
		t.Errorf("prompt = %q, want the framed text", got.Content)
	}
	if len(got.Images) != 0 {
		t.Errorf("a text file produced images: %+v", got.Images)
	}
}

// TestChatRefusesTooManyAttachments checks the hard limit over the endpoint:
// four files are an error frame, and the provider is never called.
func TestChatRefusesTooManyAttachments(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(textEvents("ок"))
	small := map[string]any{"name": "a.png", "mime": "image/png", "size": 4, "data": dataURL("image/png", []byte("png!"))}
	status, body := f.post(t, "/api/chat", map[string]any{
		"slot":        "chat",
		"prompt":      "четыре файла",
		"attachments": []map[string]any{small, small, small, small},
	})
	if status != 200 {
		t.Fatalf("status = %d, want the stream started, body = %s", status, body)
	}
	frames := parseSSE(t, body)
	errored, ok := find(frames, "error")
	if !ok || !strings.Contains(errored.data["message"], "не больше 3") {
		t.Fatalf("frames = %+v, want the count refusal", frames)
	}
	if f.provider.count() != 0 {
		t.Errorf("the provider was called %d times for a refused question", f.provider.count())
	}
}

// TestMessageImagesMarshal checks the wire form the provider receives: the
// images become image_url content parts beside the text.
func TestMessageImagesMarshal(t *testing.T) {
	m := core.Message{Role: "user", Content: "смотри", Images: []string{"data:image/png;base64,AA"}}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"image_url"`) || !strings.Contains(string(data), "data:image/png;base64,AA") {
		t.Errorf("wire = %s, want the image_url part", data)
	}
}
