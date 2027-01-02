// Package docx writes a minimal Word document (.docx) with a title and paragraphs.
// Only the Go standard library is used (no extra licences).
package docx

import (
	"archive/zip"
	"encoding/xml"
	"io"
	"strings"
)

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func para(text string, bold bool, size int) string {
	rpr := ""
	if bold || size > 0 {
		rpr = "<w:rPr>"
		if bold {
			rpr += "<w:b/>"
		}
		if size > 0 {
			rpr += `<w:sz w:val="` + itoa(size*2) + `"/>`
		}
		rpr += "</w:rPr>"
	}
	return `<w:p><w:r>` + rpr + `<w:t xml:space="preserve">` + esc(text) + `</w:t></w:r></w:p>`
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for n > 0 {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
	}
	return string(d)
}

// Write creates the document: title (bold, large), subtitle lines, then the body split into paragraphs.
func Write(w io.Writer, title string, subtitle []string, body string) error {
	var doc strings.Builder
	doc.WriteString(para(title, true, 16))
	for _, s := range subtitle {
		doc.WriteString(para(s, false, 10))
	}
	doc.WriteString(para("", false, 0))
	for _, p := range strings.Split(body, "\n") {
		doc.WriteString(para(p, false, 11))
	}
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
			doc.String() + `</w:body></w:document>`,
	}
	z := zip.NewWriter(w)
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"} {
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(f, files[name]); err != nil {
			return err
		}
	}
	return z.Close()
}
