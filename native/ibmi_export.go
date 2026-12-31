package native

// The files an IBM i export is saved as.

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"

	"kaliumterm/i18n"
)

var plainNumber = regexp.MustCompile(`^-?(\d+(\.\d*)?|\.\d+)$`)

// number reports a cell that is safe to treat as a number.
func (c ibmiCell) number() bool { return !c.quoted && plainNumber.MatchString(c.text) }

// csvSafe keeps a spreadsheet from reading a value as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r\n", rune(s[0])) {
		return "'" + s
	}
	return s
}

// tableCSV starts with a byte order mark, without which Excel misreads UTF-8.
func tableCSV(t *ibmiTable) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString("\ufeff")
	w := csv.NewWriter(&out)
	w.UseCRLF = true
	record := make([]string, len(t.names))
	for i, name := range t.names {
		record[i] = csvSafe(name)
	}
	_ = w.Write(record)
	for _, row := range t.rows {
		for i, cell := range row {
			if record[i] = cell.text; !cell.number() {
				record[i] = csvSafe(cell.text)
			}
		}
		_ = w.Write(record)
	}
	w.Flush()
	return out.Bytes(), w.Error()
}

func tableHTML(t *ibmiTable) []byte {
	var out bytes.Buffer
	out.WriteString("<!DOCTYPE html>\n<html><head><meta charset=\"utf-8\"><title>Export</title>" +
		"<style>table{border-collapse:collapse}th,td{border:1px solid #999;padding:2px 6px;white-space:pre}td.n{text-align:right}</style>" +
		"</head><body><table>\n<tr>")
	for _, name := range t.names {
		out.WriteString("<th>" + html.EscapeString(name) + "</th>")
	}
	out.WriteString("</tr>\n")
	for _, row := range t.rows {
		out.WriteString("<tr>")
		for _, cell := range row {
			open := "<td>"
			if cell.number() {
				open = `<td class="n">`
			}
			out.WriteString(open + html.EscapeString(cell.text) + "</td>")
		}
		out.WriteString("</tr>\n")
	}
	out.WriteString("</table></body></html>\n")
	return out.Bytes()
}

const (
	xmlHead   = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	sheetNS   = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	officeNS  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	packageNS = "http://schemas.openxmlformats.org/package/2006/relationships"
	sheetType = "application/vnd.openxmlformats-officedocument.spreadsheetml."
)

// tableXLSX is a workbook of one sheet. Text is stored as inline strings,
// which are never formulas, and marked to stay text when edited.
func tableXLSX(t *ibmiTable) ([]byte, error) {
	if len(t.names) > 16_384 {
		return nil, errors.New(i18n.T("too many fields for an Excel sheet"))
	}
	var sheet bytes.Buffer
	sheet.WriteString(xmlHead + `<worksheet xmlns="` + sheetNS + `"><sheetData>`)
	text := func(s string) error {
		if utf8.RuneCountInString(s) > 32_767 {
			return errors.New(i18n.T("a value is too long for an Excel cell; save as CSV"))
		}
		sheet.WriteString(`<c t="inlineStr" s="1"><is><t xml:space="preserve">`)
		_ = xml.EscapeText(&sheet, []byte(s))
		sheet.WriteString(`</t></is></c>`)
		return nil
	}
	sheet.WriteString("<row>")
	for _, name := range t.names {
		if err := text(name); err != nil {
			return nil, err
		}
	}
	sheet.WriteString("</row>")
	for _, row := range t.rows {
		sheet.WriteString("<row>")
		for _, cell := range row {
			// Excel keeps 15 digits: longer numbers stay text to stay exact.
			digits := strings.TrimLeft(strings.NewReplacer("-", "", ".", "").Replace(cell.text), "0")
			if cell.number() && len(digits) <= 15 {
				sheet.WriteString("<c><v>" + cell.text + "</v></c>")
			} else if err := text(cell.text); err != nil {
				return nil, err
			}
		}
		sheet.WriteString("</row>")
	}
	sheet.WriteString("</sheetData></worksheet>")

	part := func(name, kind string) string {
		return fmt.Sprintf(`<Override PartName="/xl/%s" ContentType="%s%s+xml"/>`, name, sheetType, kind)
	}
	relation := func(id, kind, target string) string {
		return fmt.Sprintf(`<Relationship Id="%s" Type="%s/%s" Target="%s"/>`, id, officeNS, kind, target)
	}
	relations := func(body string) string {
		return `<Relationships xmlns="` + packageNS + `">` + body + `</Relationships>`
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, file := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			part("workbook.xml", "sheet.main") + part("worksheets/sheet1.xml", "worksheet") + part("styles.xml", "styles") + `</Types>`},
		{"_rels/.rels", relations(relation("rId1", "officeDocument", "xl/workbook.xml"))},
		{"xl/workbook.xml", `<workbook xmlns="` + sheetNS + `" xmlns:r="` + officeNS + `"><sheets><sheet name="Export" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", relations(relation("rId1", "worksheet", "worksheets/sheet1.xml") + relation("rId2", "styles", "styles.xml"))},
		{"xl/styles.xml", `<styleSheet xmlns="` + sheetNS + `"><fonts count="1"><font/></fonts><fills count="1"><fill/></fills>` +
			`<borders count="1"><border/></borders><cellStyleXfs count="1"><xf/></cellStyleXfs>` +
			`<cellXfs count="2"><xf/><xf numFmtId="49" quotePrefix="1" applyNumberFormat="1"/></cellXfs></styleSheet>`},
		{"xl/worksheets/sheet1.xml", ""},
	} {
		w, err := z.Create(file[0])
		if err != nil {
			return nil, err
		}
		content := []byte(xmlHead + file[1])
		if file[1] == "" {
			content = sheet.Bytes()
		}
		if _, err := w.Write(content); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
