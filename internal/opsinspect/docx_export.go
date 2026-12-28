package opsinspect

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"
)

var (
	mdHeadingRe    = regexp.MustCompile(`^(#{1,4})\s+(.*)$`)
	mdBulletListRe = regexp.MustCompile(`^[-*•]\s+(.*)$`)
	mdNumberListRe = regexp.MustCompile(`^\d+\.\s+(.*)$`)
	mdInlineFmtRe  = regexp.MustCompile("(\\*\\*[^*]+\\*\\*|`[^`]+`)")
	mdTableSepRe   = regexp.MustCompile(`^:?-{2,}:?$`)
)

const docxContentTypesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
  <Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
</Types>`

const docxRootRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`

const docxDocumentRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`

const docxStylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:docDefaults>
    <w:rPrDefault>
      <w:rPr>
        <w:rFonts w:ascii="Microsoft YaHei" w:hAnsi="Microsoft YaHei" w:eastAsia="Microsoft YaHei" w:cs="Microsoft YaHei"/>
        <w:sz w:val="21"/>
        <w:szCs w:val="21"/>
      </w:rPr>
    </w:rPrDefault>
    <w:pPrDefault>
      <w:pPr>
        <w:spacing w:after="100" w:line="276" w:lineRule="auto"/>
      </w:pPr>
    </w:pPrDefault>
  </w:docDefaults>
  <w:style w:type="paragraph" w:default="1" w:styleId="Normal">
    <w:name w:val="Normal"/>
  </w:style>
  <w:style w:type="paragraph" w:styleId="Heading1">
    <w:name w:val="heading 1"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:spacing w:before="240" w:after="120"/></w:pPr>
    <w:rPr><w:b/><w:color w:val="1F2937"/><w:sz w:val="32"/><w:szCs w:val="32"/></w:rPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="Heading2">
    <w:name w:val="heading 2"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:spacing w:before="200" w:after="100"/></w:pPr>
    <w:rPr><w:b/><w:color w:val="1F2937"/><w:sz w:val="28"/><w:szCs w:val="28"/></w:rPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="Heading3">
    <w:name w:val="heading 3"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:spacing w:before="160" w:after="80"/></w:pPr>
    <w:rPr><w:b/><w:color w:val="374151"/><w:sz w:val="24"/><w:szCs w:val="24"/></w:rPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="Heading4">
    <w:name w:val="heading 4"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:spacing w:before="120" w:after="60"/></w:pPr>
    <w:rPr><w:b/><w:color w:val="4B5563"/><w:sz w:val="22"/><w:szCs w:val="22"/></w:rPr>
  </w:style>
</w:styles>`

// ExportMarkdownToDocx converts a Markdown troubleshooting report into a valid
// OOXML .docx byte slice using only the Go standard library (archive/zip + encoding/xml).
func ExportMarkdownToDocx(markdown string) ([]byte, error) {
	docXML := buildDocxDocumentXML(markdown)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	entries := []struct {
		name string
		body string
	}{
		{"[Content_Types].xml", docxContentTypesXML},
		{"_rels/.rels", docxRootRelsXML},
		{"word/_rels/document.xml.rels", docxDocumentRelsXML},
		{"word/styles.xml", docxStylesXML},
		{"word/document.xml", docXML},
	}
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			_ = zw.Close()
			return nil, fmt.Errorf("create zip entry %s: %w", e.name, err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			_ = zw.Close()
			return nil, fmt.Errorf("write zip entry %s: %w", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("close docx archive: %w", err)
	}
	return buf.Bytes(), nil
}

func buildDocxDocumentXML(markdown string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)

	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	inCode := false
	var codeBuf []string
	var tableBuf []string

	flushTable := func() {
		if len(tableBuf) == 0 {
			return
		}
		writeDocxTable(&b, tableBuf)
		tableBuf = nil
	}
	flushCode := func() {
		if len(codeBuf) == 0 {
			return
		}
		writeDocxCodeBlock(&b, codeBuf)
		codeBuf = nil
	}

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "```") {
			flushTable()
			if inCode {
				flushCode()
				inCode = false
			} else {
				inCode = true
			}
			continue
		}
		if inCode {
			codeBuf = append(codeBuf, rawLine)
			continue
		}
		if strings.HasPrefix(trimmed, "|") && strings.Contains(trimmed[1:], "|") {
			tableBuf = append(tableBuf, trimmed)
			continue
		}
		flushTable()

		if trimmed == "" || trimmed == "---" {
			continue
		}
		if m := mdHeadingRe.FindStringSubmatch(trimmed); len(m) == 3 {
			level := len(m[1])
			if level > 4 {
				level = 4
			}
			b.WriteString(fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="Heading%d"/></w:pPr>`, level))
			writeDocxInlineRuns(&b, strings.TrimSpace(m[2]), false)
			b.WriteString(`</w:p>`)
			continue
		}
		if strings.HasPrefix(trimmed, ">") {
			text := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			b.WriteString(`<w:p><w:pPr><w:ind w:left="360"/><w:pBdr><w:left w:val="single" w:sz="12" w:space="8" w:color="9CA3AF"/></w:pBdr></w:pPr>`)
			writeDocxInlineRuns(&b, text, false)
			b.WriteString(`</w:p>`)
			continue
		}
		if m := mdBulletListRe.FindStringSubmatch(trimmed); len(m) == 2 {
			b.WriteString(`<w:p><w:pPr><w:ind w:left="360" w:hanging="180"/></w:pPr>`)
			writeDocxRun(&b, "• ", false, false)
			writeDocxInlineRuns(&b, strings.TrimSpace(m[1]), false)
			b.WriteString(`</w:p>`)
			continue
		}
		if m := mdNumberListRe.FindStringSubmatch(trimmed); len(m) == 2 {
			prefix := trimmed[:strings.IndexByte(trimmed, '.')+1] + " "
			b.WriteString(`<w:p><w:pPr><w:ind w:left="360" w:hanging="220"/></w:pPr>`)
			writeDocxRun(&b, prefix, false, false)
			writeDocxInlineRuns(&b, strings.TrimSpace(m[1]), false)
			b.WriteString(`</w:p>`)
			continue
		}
		b.WriteString(`<w:p>`)
		writeDocxInlineRuns(&b, trimmed, false)
		b.WriteString(`</w:p>`)
	}
	flushTable()
	flushCode()

	b.WriteString(`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>`)
	b.WriteString(`</w:body></w:document>`)
	return b.String()
}

func writeDocxCodeBlock(b *strings.Builder, lines []string) {
	b.WriteString(`<w:p><w:pPr><w:shd w:val="clear" w:color="auto" w:fill="F3F4F6"/><w:spacing w:before="60" w:after="100" w:line="240" w:lineRule="auto"/></w:pPr>`)
	for i, line := range lines {
		if i > 0 {
			b.WriteString(`<w:r><w:br/></w:r>`)
		}
		writeDocxRun(b, line, false, true)
	}
	b.WriteString(`</w:p>`)
}

func writeDocxTable(b *strings.Builder, tableLines []string) {
	var rows [][]string
	maxCols := 0
	for _, raw := range tableLines {
		stripped := strings.Trim(strings.TrimSpace(raw), "|")
		parts := strings.Split(stripped, "|")
		cells := make([]string, 0, len(parts))
		isSep := true
		for _, p := range parts {
			c := strings.TrimSpace(p)
			cells = append(cells, c)
			if c != "" && !mdTableSepRe.MatchString(strings.ReplaceAll(c, " ", "")) {
				isSep = false
			}
		}
		if isSep {
			continue
		}
		if len(cells) > maxCols {
			maxCols = len(cells)
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 || maxCols == 0 {
		return
	}
	b.WriteString(`<w:tbl><w:tblPr><w:tblBorders>`)
	for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
		b.WriteString(fmt.Sprintf(`<w:%s w:val="single" w:sz="4" w:space="0" w:color="D1D5DB"/>`, side))
	}
	b.WriteString(`</w:tblBorders></w:tblPr>`)
	for rIdx, row := range rows {
		b.WriteString(`<w:tr>`)
		for cIdx := 0; cIdx < maxCols; cIdx++ {
			val := ""
			if cIdx < len(row) {
				val = row[cIdx]
			}
			b.WriteString(`<w:tc>`)
			if rIdx == 0 {
				b.WriteString(`<w:tcPr><w:shd w:val="clear" w:color="auto" w:fill="F3F4F6"/></w:tcPr>`)
			}
			b.WriteString(`<w:p>`)
			writeDocxInlineRuns(b, val, rIdx == 0)
			b.WriteString(`</w:p></w:tc>`)
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
}

func writeDocxInlineRuns(b *strings.Builder, text string, forceBold bool) {
	pos := 0
	for _, loc := range mdInlineFmtRe.FindAllStringIndex(text, -1) {
		if loc[0] > pos {
			writeDocxRun(b, text[pos:loc[0]], forceBold, false)
		}
		tok := text[loc[0]:loc[1]]
		switch {
		case strings.HasPrefix(tok, "**") && strings.HasSuffix(tok, "**") && len(tok) > 4:
			writeDocxRun(b, tok[2:len(tok)-2], true, false)
		case strings.HasPrefix(tok, "`") && strings.HasSuffix(tok, "`") && len(tok) > 2:
			writeDocxRun(b, tok[1:len(tok)-1], forceBold, true)
		default:
			writeDocxRun(b, tok, forceBold, false)
		}
		pos = loc[1]
	}
	if pos < len(text) {
		writeDocxRun(b, text[pos:], forceBold, false)
	}
}

func writeDocxRun(b *strings.Builder, text string, bold, mono bool) {
	cleaned := stripInvalidXMLChars(text)
	if cleaned == "" {
		return
	}
	b.WriteString(`<w:r>`)
	if bold || mono {
		b.WriteString(`<w:rPr>`)
		if bold {
			b.WriteString(`<w:b/>`)
		}
		if mono {
			b.WriteString(`<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:cs="Consolas"/><w:sz w:val="18"/><w:szCs w:val="18"/>`)
		}
		b.WriteString(`</w:rPr>`)
	}
	b.WriteString(`<w:t xml:space="preserve">`)
	_ = xml.EscapeText(b, []byte(cleaned))
	b.WriteString(`</w:t></w:r>`)
}

func stripInvalidXMLChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x9 || r == 0xA || r == 0xD || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}
