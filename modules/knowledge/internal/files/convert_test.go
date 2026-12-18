package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

type zipEntry struct {
	name string
	body string
}

func makeZip(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		w, err := zw.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func convertCode(t *testing.T, err error) string {
	t.Helper()
	var ce *convertError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v, want a convertError", err)
	}
	return ce.code
}

const docxXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Title"/></w:pPr><w:r><w:t>Annual Report</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Chapter One</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>Section</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading3"/></w:pPr><w:r><w:t>Subsection</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading4"/></w:pPr><w:r><w:t>Fourth</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading5"/></w:pPr><w:r><w:t>Fifth</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading6"/></w:pPr><w:r><w:t>Sixth</w:t></w:r></w:p>
    <w:p><w:r><w:t>Hello </w:t></w:r><w:r><w:t>world</w:t></w:r></w:p>
    <w:tbl>
      <w:tr>
        <w:tc><w:p><w:r><w:t>Name</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>Note</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:p><w:r><w:t>A|B</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>ok</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
  </w:body>
</w:document>`

func makeDOCX(t *testing.T) []byte {
	t.Helper()
	return makeZip(t, zipEntry{name: "word/document.xml", body: docxXML})
}

func TestConvertDOCX(t *testing.T) {
	text, markdown, err := convert(context.Background(), mediaDOCX, "report.docx", makeDOCX(t))
	if err != nil {
		t.Fatal(err)
	}
	if !markdown {
		t.Error("DOCX conversion should split as Markdown")
	}
	for _, want := range []string{
		"# Annual Report",
		"# Chapter One",
		"## Section",
		"### Subsection",
		"#### Fourth",
		"##### Fifth",
		"###### Sixth",
		"Hello world",
		"| Name | Note |\n| --- | --- |\n| A\\|B | ok |",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("DOCX text missing %q:\n%s", want, text)
		}
	}

	if _, _, err := convert(context.Background(), mediaDOCX, "broken.docx", []byte("not a zip")); convertCode(t, err) != codeUnreadable {
		t.Errorf("broken zip code = %q, want %q", convertCode(t, err), codeUnreadable)
	}
	missing := makeZip(t, zipEntry{name: "word/styles.xml", body: "<styles/>"})
	if _, _, err := convert(context.Background(), mediaDOCX, "missing.docx", missing); convertCode(t, err) != codeUnreadable {
		t.Errorf("missing document.xml code = %q, want %q", convertCode(t, err), codeUnreadable)
	}
	malformed := makeZip(t, zipEntry{name: "word/document.xml", body: "<w:document>"})
	if _, _, err := convert(context.Background(), mediaDOCX, "malformed.docx", malformed); convertCode(t, err) != codeUnreadable {
		t.Errorf("malformed xml code = %q, want %q", convertCode(t, err), codeUnreadable)
	}
	blank := makeZip(t, zipEntry{name: "word/document.xml", body: `<w:document xmlns:w="w"><w:body><w:p/></w:body></w:document>`})
	if _, _, err := convert(context.Background(), mediaDOCX, "blank.docx", blank); convertCode(t, err) != codeNoText {
		t.Errorf("blank docx code = %q, want %q", convertCode(t, err), codeNoText)
	}
}

func makeXLSX(t *testing.T, rows int) []byte {
	t.Helper()
	f := excelize.NewFile()
	if err := f.SetSheetName("Sheet1", "Data"); err != nil {
		t.Fatal(err)
	}
	_ = f.SetCellValue("Data", "A1", "Item")
	_ = f.SetCellValue("Data", "B1", "Qty")
	_ = f.SetCellValue("Data", "A2", "Apple")
	_ = f.SetCellValue("Data", "B2", "3")
	_ = f.SetCellValue("Data", "A3", "Pear|Plum")
	_ = f.SetCellValue("Data", "B3", "5")
	if _, err := f.NewSheet("Empty"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < rows; i++ {
		_ = f.SetCellValue("Data", fmt.Sprintf("A%d", i+4), fmt.Sprintf("row %d", i+1))
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestConvertXLSX(t *testing.T) {
	text, markdown, err := convert(context.Background(), mediaXLSX, "book.xlsx", makeXLSX(t, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !markdown {
		t.Error("XLSX conversion should split as Markdown")
	}
	for _, want := range []string{"## Data", "| Item | Qty |", "| --- | --- |", "| Apple | 3 |", "| Pear\\|Plum | 5 |"} {
		if !strings.Contains(text, want) {
			t.Errorf("XLSX text missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "## Empty") {
		t.Errorf("empty sheet was included:\n%s", text)
	}

	if _, _, err := convert(context.Background(), mediaXLSX, "broken.xlsx", []byte("not a zip")); convertCode(t, err) != codeUnreadable {
		t.Errorf("broken xlsx code = %q, want %q", convertCode(t, err), codeUnreadable)
	}
}

func TestConvertXLSXRowLimit(t *testing.T) {
	// Three rows are added by makeXLSX itself.
	text, _, err := convert(context.Background(), mediaXLSX, "big.xlsx", makeXLSX(t, 5000))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "(3 more rows left out)") {
		t.Errorf("row limit notice missing:\n%s", text[max(0, len(text)-200):])
	}
}

const slideXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main">
  <p:cSld><p:spTree><p:sp><p:txBody>
    <a:bodyPr/>
    <a:p><a:r><a:rPr lang="en-US"/><a:t>Slide %s title</a:t></a:r></a:p>
    <a:p><a:r><a:t>Slide %s body</a:t></a:r></a:p>
  </p:txBody></p:sp></p:spTree></p:cSld>
</p:sld>`

func makePPTX(t *testing.T) []byte {
	t.Helper()
	return makeZip(t,
		zipEntry{name: "ppt/slides/slide10.xml", body: fmt.Sprintf(slideXML, "10", "10")},
		zipEntry{name: "ppt/slides/slide2.xml", body: fmt.Sprintf(slideXML, "2", "2")},
		zipEntry{name: "ppt/slides/_rels/slide2.xml.rels", body: `<Relationships/>`},
	)
}

func TestConvertPPTX(t *testing.T) {
	text, markdown, err := convert(context.Background(), mediaPPTX, "deck.pptx", makePPTX(t))
	if err != nil {
		t.Fatal(err)
	}
	if !markdown {
		t.Error("PPTX conversion should split as Markdown")
	}
	pos2 := strings.Index(text, "## Slide 2\nSlide 2 title\nSlide 2 body")
	pos10 := strings.Index(text, "## Slide 10\nSlide 10 title\nSlide 10 body")
	if pos2 < 0 || pos10 < 0 {
		t.Fatalf("slides missing or formatted differently:\n%s", text)
	}
	if pos2 > pos10 {
		t.Errorf("slide 10 comes before slide 2:\n%s", text)
	}
	if _, _, err := convert(context.Background(), mediaPPTX, "broken.pptx", []byte("not a zip")); convertCode(t, err) != codeUnreadable {
		t.Errorf("broken pptx code = %q, want %q", convertCode(t, err), codeUnreadable)
	}
	noSlides := makeZip(t, zipEntry{name: "ppt/presentation.xml", body: "<p:presentation/>"})
	if _, _, err := convert(context.Background(), mediaPPTX, "empty.pptx", noSlides); convertCode(t, err) != codeNoText {
		t.Errorf("no slides code = %q, want %q", convertCode(t, err), codeNoText)
	}
}

func makePDF(t *testing.T, pages ...string) []byte {
	t.Helper()
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var kids []string
	for _, text := range pages {
		escaped := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(text)
		content := "BT /F1 12 Tf 72 720 Td (" + escaped + ") Tj ET"
		pageObj := len(objs) + 1
		contentObj := pageObj + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObj))
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentObj))
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages))
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, obj := range objs {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objs)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return buf.Bytes()
}

func TestConvertPDF(t *testing.T) {
	first := "First page contains enough searchable text to pass the scan check."
	second := "Second page adds more words so the page break is exercised."
	text, markdown, err := convert(context.Background(), mediaPDF, "doc.pdf", makePDF(t, first, second))
	if err != nil {
		t.Fatal(err)
	}
	if !markdown {
		t.Error("PDF conversion should split as Markdown")
	}
	if !strings.Contains(text, first+"\n\n"+second) {
		t.Errorf("PDF pages not separated by a blank line:\n%q", text)
	}

	short, _, err := convert(context.Background(), mediaPDF, "scan.pdf", makePDF(t, "Hi"))
	if convertCode(t, err) != codeNoText {
		t.Errorf("short PDF code = %q (text %q), want %q", convertCode(t, err), short, codeNoText)
	}
	if _, _, err := convert(context.Background(), mediaPDF, "broken.pdf", []byte("%PDF-1.4 not really")); convertCode(t, err) != codeUnreadable {
		t.Errorf("broken PDF code = %q, want %q", convertCode(t, err), codeUnreadable)
	}
}

// TestConvertPDFChinese reads a real PDF with a CID font (generated by
// reportlab, kept in testdata) and expects readable Chinese back.
func TestConvertPDFChinese(t *testing.T) {
	data, err := os.ReadFile("testdata/cjk.pdf")
	if err != nil {
		t.Fatal(err)
	}
	text, _, err := convert(context.Background(), mediaPDF, "cjk.pdf", data)
	if err != nil {
		t.Fatal(err)
	}
	if want := "知识库文件转换测试"; !strings.Contains(text, want) {
		t.Errorf("Chinese PDF text missing %q:\n%q", want, text)
	}
}

func TestConvertLegacyAndOctetStream(t *testing.T) {
	for _, media := range []string{mediaDOC, mediaXLS, mediaPPT, "application/json"} {
		if _, _, err := convert(context.Background(), media, "old.doc", []byte("legacy")); convertCode(t, err) != codeUnsupportedType {
			t.Errorf("%s code = %q, want %q", media, convertCode(t, err), codeUnsupportedType)
		}
	}
	if _, _, err := convert(context.Background(), mediaOctet, "old.doc", []byte("legacy")); convertCode(t, err) != codeUnsupportedType {
		t.Errorf("octet-stream .doc code = %q, want %q", convertCode(t, err), codeUnsupportedType)
	}
	if _, _, err := convert(context.Background(), mediaOctet, "archive.bin", []byte("??")); convertCode(t, err) != codeUnsupportedType {
		t.Errorf("octet-stream .bin code = %q, want %q", convertCode(t, err), codeUnsupportedType)
	}

	text, markdown, err := convert(context.Background(), mediaOctet, "notes.txt", []byte("plain note"))
	if err != nil || text != "plain note" || markdown {
		t.Errorf("octet-stream .txt = %q, %v, %v", text, markdown, err)
	}
	if text, markdown, err := convert(context.Background(), mediaOctet, "notes.md", []byte("# Md")); err != nil || text != "# Md" || !markdown {
		t.Errorf("octet-stream .md = %q, %v, %v", text, markdown, err)
	}
	text, markdown, err = convert(context.Background(), mediaOctet, "report.docx", makeDOCX(t))
	if err != nil || !markdown || !strings.Contains(text, "# Annual Report") {
		t.Errorf("octet-stream .docx = %q, %v, %v", text, markdown, err)
	}
}
