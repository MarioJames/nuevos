package files

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/xuri/excelize/v2"
)

const (
	mediaPlain      = "text/plain"
	mediaMarkdown   = "text/markdown"
	mediaPDF        = "application/pdf"
	mediaDOCX       = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mediaXLSX       = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mediaPPTX       = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	mediaDOC        = "application/msword"
	mediaXLS        = "application/vnd.ms-excel"
	mediaPPT        = "application/vnd.ms-powerpoint"
	mediaOctet      = "application/octet-stream"
	maxSheetRows    = 5000
	maxZipEntrySize = 128 << 20
	maxUnzipSize    = 256 << 20
	maxUnzipXMLSize = 64 << 20
)

const (
	codeNoText          = "no_text"
	codeUnsupportedType = "unsupported_type"
	codeUnreadable      = "unreadable"
)

type convertError struct{ code string }

func (e *convertError) Error() string { return e.code }

func convertFail(code string) error { return &convertError{code: code} }

// resolveMediaType maps an octet-stream upload to its type by file extension.
func resolveMediaType(media, name string) string {
	if media != mediaOctet {
		return media
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt":
		return mediaPlain
	case ".md", ".markdown":
		return mediaMarkdown
	case ".pdf":
		return mediaPDF
	case ".docx":
		return mediaDOCX
	case ".xlsx":
		return mediaXLSX
	case ".pptx":
		return mediaPPTX
	case ".doc":
		return mediaDOC
	case ".xls":
		return mediaXLS
	case ".ppt":
		return mediaPPT
	default:
		return media
	}
}

func uploadMediaAllowed(media string) bool {
	switch media {
	case mediaPlain, mediaMarkdown, mediaPDF, mediaDOCX, mediaXLSX, mediaPPTX, mediaDOC, mediaXLS, mediaPPT, mediaOctet:
		return true
	}
	return false
}

func isTextMedia(media string) bool {
	return media == mediaPlain || media == mediaMarkdown
}

// convert returns Markdown text for the uploaded formats. markdown tells the
// splitter whether to treat the result as Markdown.
func convert(ctx context.Context, media, name string, content []byte) (text string, markdown bool, err error) {
	media = resolveMediaType(media, name)
	switch media {
	case mediaPlain:
		return string(content), false, nil
	case mediaMarkdown:
		return string(content), true, nil
	case mediaPDF:
		text, err = convertPDF(ctx, content)
	case mediaDOCX:
		text, err = convertDOCX(content)
	case mediaXLSX:
		text, err = convertXLSX(content)
	case mediaPPTX:
		text, err = convertPPTX(content)
	default:
		return "", false, convertFail(codeUnsupportedType)
	}
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(text) == "" {
		return "", false, convertFail(codeNoText)
	}
	return text, true, nil
}

// The PDF pool starts on the first PDF, so a deployment that never receives
// one pays nothing for it. PDFium through WebAssembly reads the embedded
// subset CID fonts that Word, WPS and browsers produce, which simpler
// extractors garble.
var (
	pdfOnce sync.Once
	pdfPool pdfium.Pool
	pdfErr  error
)

func getPDFPool() (pdfium.Pool, error) {
	pdfOnce.Do(func() {
		pdfPool, pdfErr = webassembly.Init(webassembly.Config{MinIdle: 1, MaxIdle: 2, MaxTotal: 2})
	})
	return pdfPool, pdfErr
}

// closePDFPool releases the pool when the module closes.
func closePDFPool() {
	if pdfPool != nil {
		_ = pdfPool.Close()
	}
}

func convertPDF(ctx context.Context, data []byte) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text, err = "", convertFail(codeUnreadable)
		}
	}()
	pool, err := getPDFPool()
	if err != nil {
		return "", err
	}
	instance, err := pool.GetInstanceWithContext(ctx)
	if err != nil {
		return "", err
	}
	defer instance.Close()
	// No password is supplied, so an encrypted file fails to open here.
	opened, err := instance.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return "", convertFail(codeUnreadable)
	}
	document := opened.Document
	defer instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: document})
	count, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: document})
	if err != nil {
		return "", convertFail(codeUnreadable)
	}
	var pages []string
	for i := 0; i < count.PageCount; i++ {
		pageText, err := instance.GetPageText(&requests.GetPageText{
			Page: requests.Page{ByIndex: &requests.PageByIndex{Document: document, Index: i}},
		})
		if err != nil {
			return "", convertFail(codeUnreadable)
		}
		page := strings.ReplaceAll(pageText.Text, "\r\n", "\n")
		page = strings.ReplaceAll(page, "\r", "\n")
		page = strings.TrimSpace(page)
		if page != "" {
			pages = append(pages, page)
		}
	}
	text = strings.Join(pages, "\n\n")
	if countNonSpace(text) < 50 {
		return "", convertFail(codeNoText)
	}
	return text, nil
}

func countNonSpace(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

type xmlNode struct {
	name     string
	attrs    []xml.Attr
	text     strings.Builder
	children []*xmlNode
}

func (n *xmlNode) attr(name string) string {
	for _, a := range n.attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func parseXML(data []byte) (*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var root *xmlNode
	var stack []*xmlNode
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xmlNode{name: t.Name.Local, attrs: t.Attr}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, n)
			} else if root != nil {
				return nil, errors.New("multiple root elements")
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("unexpected closing element")
			}
			stack = stack[:len(stack)-1]
		}
	}
	if root == nil || len(stack) != 0 {
		return nil, errors.New("empty XML document")
	}
	return root, nil
}

func readZipEntry(f *zip.File) ([]byte, error) {
	if f.Flags&0x1 != 0 {
		return nil, errors.New("encrypted zip entry")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxZipEntrySize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxZipEntrySize {
		return nil, errors.New("zip entry too large")
	}
	return data, nil
}

func openZip(data []byte) (*zip.Reader, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.Flags&0x1 != 0 {
			return nil, errors.New("encrypted zip")
		}
	}
	return zr, nil
}

func convertDOCX(data []byte) (string, error) {
	zr, err := openZip(data)
	if err != nil {
		return "", convertFail(codeUnreadable)
	}
	var doc *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			doc = f
			break
		}
	}
	if doc == nil {
		return "", convertFail(codeUnreadable)
	}
	raw, err := readZipEntry(doc)
	if err != nil {
		return "", convertFail(codeUnreadable)
	}
	root, err := parseXML(raw)
	if err != nil {
		return "", convertFail(codeUnreadable)
	}
	body := findChild(root, "body")
	if body == nil {
		return "", convertFail(codeUnreadable)
	}
	var lines []string
	if err := docxBlocks(body, &lines); err != nil {
		return "", convertFail(codeUnreadable)
	}
	return strings.Join(lines, "\n"), nil
}

func findChild(n *xmlNode, name string) *xmlNode {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

func docxBlocks(n *xmlNode, lines *[]string) error {
	for _, c := range n.children {
		switch c.name {
		case "p":
			*lines = append(*lines, docxParagraph(c))
		case "tbl":
			if table := markdownTable(docxRows(c)); table != "" {
				*lines = append(*lines, table)
			}
		case "pPr", "rPr", "sectPr", "tblPr", "tblGrid", "trPr", "tcPr":
			// Formatting and properties hold no document text.
		default:
			if err := docxBlocks(c, lines); err != nil {
				return err
			}
		}
	}
	return nil
}

func docxParagraphText(p *xmlNode) string {
	var text strings.Builder
	collectText(p, "t", &text)
	return text.String()
}

func docxParagraph(p *xmlNode) string {
	line := docxParagraphText(p)
	var style string
	if pPr := findChild(p, "pPr"); pPr != nil {
		if pStyle := findChild(pPr, "pStyle"); pStyle != nil {
			style = pStyle.attr("val")
		}
	}
	if prefix := headingPrefix(style); prefix != "" && strings.TrimSpace(line) != "" {
		return prefix + strings.TrimSpace(line)
	}
	return line
}

func headingPrefix(style string) string {
	switch style {
	case "Title", "Heading1":
		return "# "
	case "Heading2":
		return "## "
	case "Heading3":
		return "### "
	case "Heading4":
		return "#### "
	case "Heading5":
		return "##### "
	case "Heading6":
		return "###### "
	}
	return ""
}

func collectText(n *xmlNode, name string, out *strings.Builder) {
	for _, c := range n.children {
		if c.name == name {
			out.WriteString(c.text.String())
			continue
		}
		collectText(c, name, out)
	}
}

func docxRows(tbl *xmlNode) [][]string {
	var rows [][]string
	var collectRows func(*xmlNode)
	collectRows = func(n *xmlNode) {
		for _, c := range n.children {
			switch c.name {
			case "tr":
				var row []string
				var collectCells func(*xmlNode)
				collectCells = func(n *xmlNode) {
					for _, cell := range n.children {
						if cell.name == "tc" {
							row = append(row, docxCellText(cell))
						} else if cell.name != "tbl" {
							collectCells(cell)
						}
					}
				}
				collectCells(c)
				rows = append(rows, row)
			case "tbl", "tblPr", "tblGrid", "trPr", "tcPr":
				// Nested tables and properties are not their own rows.
			default:
				collectRows(c)
			}
		}
	}
	collectRows(tbl)
	return rows
}

func docxCellText(tc *xmlNode) string {
	var parts []string
	var collectParagraphs func(*xmlNode)
	collectParagraphs = func(n *xmlNode) {
		for _, c := range n.children {
			if c.name == "p" {
				if text := strings.TrimSpace(docxParagraphText(c)); text != "" {
					parts = append(parts, text)
				}
				continue
			}
			if c.name != "tbl" {
				collectParagraphs(c)
			}
		}
	}
	collectParagraphs(tc)
	if len(parts) == 0 {
		var text strings.Builder
		collectText(tc, "t", &text)
		return strings.TrimSpace(text.String())
	}
	return strings.Join(parts, " ")
}

func markdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	cols := 0
	for _, row := range rows {
		if len(row) > cols {
			cols = len(row)
		}
	}
	if cols == 0 {
		return ""
	}
	line := func(row []string) string {
		cells := make([]string, cols)
		for i := range cells {
			if i < len(row) {
				cells[i] = escapeCell(row[i])
			}
		}
		return "| " + strings.Join(cells, " | ") + " |"
	}
	lines := []string{line(rows[0])}
	sep := make([]string, cols)
	for i := range sep {
		sep[i] = "---"
	}
	lines = append(lines, "| "+strings.Join(sep, " | ")+" |")
	for _, row := range rows[1:] {
		lines = append(lines, line(row))
	}
	return strings.Join(lines, "\n")
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

func convertXLSX(data []byte) (string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit:    maxUnzipSize,
		UnzipXMLSizeLimit: maxUnzipXMLSize,
	})
	if err != nil {
		return "", convertFail(codeUnreadable)
	}
	defer f.Close()
	var blocks []string
	for _, sheet := range f.GetSheetList() {
		rows, err := f.GetRows(sheet)
		if err != nil {
			return "", convertFail(codeUnreadable)
		}
		if sheetIsEmpty(rows) {
			continue
		}
		more := 0
		if len(rows) > maxSheetRows {
			more = len(rows) - maxSheetRows
			rows = rows[:maxSheetRows]
		}
		table := markdownTable(rows)
		if table == "" {
			continue
		}
		block := "## " + sheet + "\n\n" + table
		if more > 0 {
			block += fmt.Sprintf("\n(%d more rows left out)", more)
		}
		blocks = append(blocks, block)
	}
	return strings.Join(blocks, "\n\n"), nil
}

func sheetIsEmpty(rows [][]string) bool {
	for _, row := range rows {
		for _, cell := range row {
			if strings.TrimSpace(cell) != "" {
				return false
			}
		}
	}
	return true
}

var slideFile = regexp.MustCompile(`^ppt/slides/slide([0-9]+)\.xml$`)

func convertPPTX(data []byte) (string, error) {
	zr, err := openZip(data)
	if err != nil {
		return "", convertFail(codeUnreadable)
	}
	type slide struct {
		number int
		file   *zip.File
	}
	var slides []slide
	for _, f := range zr.File {
		m := slideFile.FindStringSubmatch(f.Name)
		if m == nil {
			continue
		}
		number, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		slides = append(slides, slide{number: number, file: f})
	}
	sort.Slice(slides, func(i, j int) bool {
		if slides[i].number != slides[j].number {
			return slides[i].number < slides[j].number
		}
		return slides[i].file.Name < slides[j].file.Name
	})
	var blocks []string
	hasText := false
	for _, s := range slides {
		raw, err := readZipEntry(s.file)
		if err != nil {
			return "", convertFail(codeUnreadable)
		}
		root, err := parseXML(raw)
		if err != nil {
			return "", convertFail(codeUnreadable)
		}
		lines := pptxParagraphs(root)
		var body []string
		for _, line := range lines {
			if strings.TrimSpace(line) != "" {
				hasText = true
			}
			body = append(body, line)
		}
		block := fmt.Sprintf("## Slide %d", s.number)
		if len(body) > 0 {
			block += "\n" + strings.Join(body, "\n")
		}
		blocks = append(blocks, block)
	}
	if !hasText {
		return "", nil
	}
	return strings.Join(blocks, "\n\n"), nil
}

func pptxParagraphs(root *xmlNode) []string {
	var lines []string
	var walk func(*xmlNode)
	walk = func(n *xmlNode) {
		for _, c := range n.children {
			if c.name == "p" {
				var text strings.Builder
				collectText(c, "t", &text)
				lines = append(lines, text.String())
				continue
			}
			walk(c)
		}
	}
	walk(root)
	return lines
}
