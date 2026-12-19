package resume

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

var ErrUnsupportedType = errors.New("unsupported file type: upload a PDF, DOCX, TXT or MD file")

// SupportedExt reports whether a filename has an extension we can read.
func SupportedExt(filename string) (string, bool) {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".pdf", ".docx", ".txt", ".md":
		return ext, true
	}
	return ext, false
}

// ContentType returns the MIME type used when serving a stored resume.
func ContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".pdf":
		return "application/pdf"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".md":
		return "text/markdown; charset=utf-8"
	default:
		return "text/plain; charset=utf-8"
	}
}

// ExtractText pulls plain text out of a resume file.
func ExtractText(filename string, data []byte) (string, error) {
	ext, ok := SupportedExt(filename)
	if !ok {
		return "", ErrUnsupportedType
	}
	var (
		text string
		err  error
	)
	switch ext {
	case ".pdf":
		text, err = extractPDF(data)
	case ".docx":
		text, err = extractDOCX(data)
	default:
		if !utf8.Valid(data) {
			return "", errors.New("text file is not valid UTF-8")
		}
		text = string(data)
	}
	if err != nil {
		return "", err
	}
	text = Normalize(text)
	if strings.TrimSpace(text) == "" {
		return "", errors.New("no readable text found (scanned/image-only PDFs need OCR)")
	}
	return text, nil
}

func extractPDF(data []byte) (text string, err error) {
	// The PDF library can panic on malformed files; turn that into an error.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("could not read PDF: %v", r)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("could not read PDF: %w", err)
	}
	var b strings.Builder
	for i := 1; i <= reader.NumPage(); i++ {
		page := reader.Page(i)
		if page.V.IsNull() {
			continue
		}
		// Walk glyphs in content order: a Y jump starts a new line, an X gap
		// (when the font reports widths) inserts a space.
		var prev *pdf.Text
		for _, cur := range page.Content().Text {
			cur := cur
			if prev != nil {
				fs := math.Max(prev.FontSize, 1)
				switch {
				case math.Abs(cur.Y-prev.Y) > fs*0.5:
					b.WriteByte('\n')
				case prev.W > 0 && cur.X-(prev.X+prev.W) > fs*0.15 &&
					!strings.HasSuffix(prev.S, " ") && !strings.HasPrefix(cur.S, " "):
					b.WriteByte(' ')
				}
			}
			b.WriteString(cur.S)
			prev = &cur
		}
		b.WriteByte('\n')
	}
	if strings.TrimSpace(b.String()) != "" {
		return b.String(), nil
	}
	// Fallback: the library's plain-text reader.
	plain, err := reader.GetPlainText()
	if err != nil {
		return "", fmt.Errorf("could not read PDF text: %w", err)
	}
	out, err := io.ReadAll(plain)
	return string(out), err
}

func extractDOCX(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("could not open DOCX: %w", err)
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		return docxText(io.LimitReader(rc, 20<<20))
	}
	return "", errors.New("DOCX has no word/document.xml")
}

func docxText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	var b strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("could not parse DOCX: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				b.WriteByte('\t')
			case "br", "cr":
				b.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
	return b.String(), nil
}

var (
	spaceRun = regexp.MustCompile(`[ \t\x{00A0}]+`)
	blankRun = regexp.MustCompile(`\n{3,}`)
)

// Normalize collapses whitespace while keeping line structure.
func Normalize(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ToValidUTF8(text, "")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(spaceRun.ReplaceAllString(line, " "))
	}
	return strings.TrimSpace(blankRun.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}
