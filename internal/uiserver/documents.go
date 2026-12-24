package uiserver

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ledongthuc/pdf"
)

const maxOfficeXML = 4 << 20

func documentText(kind string, raw []byte) (string, error) {
	switch kind {
	case "pdf":
		return pdfText(raw)
	case "docx":
		return officeText(raw, "word/document.xml", "http://schemas.openxmlformats.org/wordprocessingml/2006/main")
	case "odt":
		return officeText(raw, "content.xml", "urn:oasis:names:tc:opendocument:xmlns:text:1.0")
	}
	return "", errors.New("неизвестный формат")
}

func pdfText(raw []byte) (out string, err error) {
	defer func() {
		if recover() != nil {
			out = ""
			err = errors.New("не удалось разобрать PDF")
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", errors.New("PDF повреждён или защищён паролем")
	}
	n := reader.NumPage()
	if n < 1 || n > 150 {
		return "", errors.New("поддерживаются PDF от 1 до 150 страниц")
	}
	var result strings.Builder
	for i := 1; i <= n; i++ {
		page := reader.Page(i)
		if page.V.IsNull() {
			continue
		}
		txt, err := page.GetPlainText(nil)
		if err != nil {
			return "", fmt.Errorf("не удалось извлечь текст страницы %d", i)
		}
		if result.Len()+len(txt)+1 > maxAttachmentTextBytes {
			return "", errors.New("извлечённый текст больше 64 КиБ. Разделите документ")
		}
		result.WriteString(txt)
		result.WriteByte('\n')
	}
	if strings.TrimSpace(result.String()) == "" {
		return "", errors.New("в PDF нет текстового слоя. Для скана нужен OCR")
	}
	return strings.TrimSpace(result.String()), nil
}

// Read only the XML part containing the document body. The archive is never
// unpacked to disk, and external relationships and macros are ignored.
func officeText(raw []byte, part, namespace string) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", errors.New("документ повреждён")
	}
	for _, file := range archive.File {
		if file.Name != part {
			continue
		}
		if file.UncompressedSize64 > maxOfficeXML {
			return "", errors.New("структура документа больше 4 МиБ")
		}
		input, err := file.Open()
		if err != nil {
			return "", errors.New("не удалось прочитать документ")
		}
		defer input.Close()
		decoder := xml.NewDecoder(io.LimitReader(input, maxOfficeXML+1))
		var result strings.Builder
		textDepth := 0
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", errors.New("повреждена разметка документа")
			}
			switch token := token.(type) {
			case xml.StartElement:
				if token.Name.Space != namespace {
					continue
				}
				switch token.Name.Local {
				case "t", "p", "h":
					textDepth++
				case "br", "line-break":
					result.WriteByte('\n')
				case "tab":
					result.WriteByte('\t')
				}
			case xml.EndElement:
				if token.Name.Space != namespace {
					continue
				}
				switch token.Name.Local {
				case "t":
					textDepth--
				case "p", "h":
					textDepth--
					result.WriteByte('\n')
				}
			case xml.CharData:
				if textDepth > 0 {
					result.Write(token)
				}
			}
			if result.Len() > maxAttachmentTextBytes {
				return "", errors.New("извлечённый текст больше 64 КиБ. Разделите документ")
			}
		}
		out := strings.TrimSpace(result.String())
		if out == "" {
			return "", errors.New("в документе нет текста")
		}
		return out, nil
	}
	return "", errors.New("в архиве нет основной части документа")
}
