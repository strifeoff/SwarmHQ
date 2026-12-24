package uiserver

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestDocumentAttachments(t *testing.T) {
	var office bytes.Buffer
	writer := zip.NewWriter(&office)
	entry, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(entry, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Word content</w:t></w:r></w:p></w:body></w:document>`)
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	pdfRaw := testPDF("PDF content")
	for _, file := range []struct {
		name, mime, want string
		raw              []byte
	}{
		{"notes.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "Word content", office.Bytes()},
		{"notes.pdf", "application/pdf", "PDF content", pdfRaw},
	} {
		got, err := prepareQuestion("Summarize", []Attachment{{Name: file.name, Mime: file.mime, Data: "data:" + file.mime + ";base64," + base64.StdEncoding.EncodeToString(file.raw)}})
		if err != nil || len(got.warnings) != 0 || !strings.Contains(got.prompt, file.want) {
			t.Fatalf("%s: %+v %v", file.name, got, err)
		}
	}
	if _, err := documentText("pdf", testPDF("")); err == nil {
		t.Fatal("empty text layer accepted")
	}
}

func testPDF(text string) []byte {
	stream := "BT /F1 14 Tf 50 50 Td (" + text + ") Tj ET"
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := []int{0}
	for i, s := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 300] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	} {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, s)
	}
	at := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, o := range offsets[1:] {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), at)
	return b.Bytes()
}
