package files

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxChunkRunes = 1600
	overlapRunes  = 200
)

// split cuts Markdown text into chunks of at most maxChunkRunes runes. Each
// chunk starts with the heading path that contains it.
func split(text string) []string { return splitText(text, true) }

// splitPlain is split without heading handling, for text/plain sources.
func splitPlain(text string) []string { return splitText(text, false) }

func splitFor(contentType, text string) []string {
	if contentType == "text/markdown" {
		return split(text)
	}
	return splitPlain(text)
}

type section struct {
	prefix string // heading path such as "# A > ## B", empty before any heading
	body   string
}

type heading struct {
	level int
	text  string
}

func splitText(text string, markdown bool) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var sections []section
	if markdown {
		sections = markdownSections(text)
	} else {
		sections = []section{{body: text}}
	}
	var out []string
	for _, s := range sections {
		out = append(out, chunkSection(s)...)
	}
	return out
}

// markdownSections groups lines by heading. Lines inside a fenced code block
// are never headings, so a "# comment" in code stays content.
func markdownSections(text string) []section {
	var sections []section
	var stack []heading
	prefix := ""
	var body []string
	flush := func() {
		sections = append(sections, section{prefix: prefix, body: strings.Join(body, "\n")})
		body = nil
	}
	inFence := false
	var fenceChar rune
	fenceLen := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if inFence {
			body = append(body, line)
			if n := fenceRun(trimmed, fenceChar); n >= fenceLen {
				inFence = false
			}
			continue
		}
		if n := fenceRun(trimmed, '`'); n >= 3 {
			inFence, fenceChar, fenceLen = true, '`', n
			body = append(body, line)
			continue
		}
		if n := fenceRun(trimmed, '~'); n >= 3 {
			inFence, fenceChar, fenceLen = true, '~', n
			body = append(body, line)
			continue
		}
		if level, title, ok := parseHeading(line); ok {
			flush()
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, heading{level, title})
			parts := make([]string, len(stack))
			for i, h := range stack {
				parts[i] = strings.Repeat("#", h.level) + " " + h.text
			}
			prefix = strings.Join(parts, " > ")
			continue
		}
		body = append(body, line)
	}
	flush()
	return sections
}

// fenceRun returns the length of the leading run of ch in s, or 0.
func fenceRun(s string, ch rune) int {
	n := 0
	for _, r := range s {
		if r != ch {
			break
		}
		n++
	}
	return n
}

// parseHeading reads an ATX heading: up to three leading spaces, 1-6 '#',
// then a space or the end of the line.
func parseHeading(line string) (level int, title string, ok bool) {
	s := line
	spaces := 0
	for strings.HasPrefix(s, " ") && spaces < 4 {
		s = s[1:]
		spaces++
	}
	if spaces > 3 {
		return 0, "", false
	}
	for level < len(s) && s[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return 0, "", false
	}
	rest := s[level:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	title = strings.TrimSpace(rest)
	// A closing run of '#' preceded by a space is not part of the title.
	if i := strings.LastIndex(title, " #"); i >= 0 && strings.Trim(title[i+1:], "# ") == "" {
		title = strings.TrimSpace(title[:i])
	}
	return level, title, true
}

func chunkSection(s section) []string {
	if strings.TrimSpace(s.body) == "" {
		return nil
	}
	avail := maxChunkRunes
	if s.prefix != "" {
		// A heading path longer than a chunk cannot be honoured in full;
		// truncate it so the body still fits the limit with room to spare.
		if runes := []rune(s.prefix); len(runes) > maxChunkRunes-overlapRunes-1 {
			s.prefix = string(runes[:maxChunkRunes-overlapRunes-1])
		}
		avail -= utf8.RuneCountInString(s.prefix) + 1 // plus the newline
	}
	withPrefix := func(body string) string {
		if s.prefix == "" {
			return body
		}
		return s.prefix + "\n" + body
	}

	var out []string
	var cur []string
	curRunes := 0
	flush := func() {
		if len(cur) > 0 {
			out = append(out, withPrefix(strings.Join(cur, "\n\n")))
			cur, curRunes = nil, 0
		}
	}
	for _, para := range paragraphs(s.body) {
		n := utf8.RuneCountInString(para)
		if n > avail {
			flush()
			for _, piece := range longParagraph(para, avail) {
				out = append(out, withPrefix(piece))
			}
			continue
		}
		extra := n
		if len(cur) > 0 {
			extra += 2
		}
		if curRunes+extra > avail {
			flush()
			extra = n
		}
		cur = append(cur, para)
		curRunes += extra
	}
	flush()
	return out
}

// paragraphs splits text at blank lines, keeping each block's lines joined.
func paragraphs(text string) []string {
	var out []string
	var block []string
	flush := func() {
		if len(block) > 0 {
			if p := strings.TrimSpace(strings.Join(block, "\n")); p != "" {
				out = append(out, p)
			}
			block = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		block = append(block, line)
	}
	flush()
	return out
}

// longParagraph cuts one paragraph that does not fit in limit runes. It
// packs whole sentences; a sentence longer than the limit is hard-cut with
// overlapRunes of overlap, the only place content is repeated.
func longParagraph(text string, limit int) []string {
	var out []string
	var cur strings.Builder
	curRunes := 0
	flush := func() {
		if curRunes > 0 {
			out = append(out, cur.String())
			cur.Reset()
			curRunes = 0
		}
	}
	for _, sentence := range sentences(text) {
		n := utf8.RuneCountInString(sentence)
		if n > limit {
			flush()
			out = append(out, hardCut(sentence, limit)...)
			continue
		}
		sep := ""
		if curRunes > 0 {
			if last := lastRune(cur.String()); isChineseEnd(last) {
				sep = ""
			} else {
				sep = " "
			}
		}
		if curRunes+len([]rune(sep))+n > limit {
			flush()
			sep = ""
		}
		cur.WriteString(sep)
		cur.WriteString(sentence)
		curRunes += utf8.RuneCountInString(sep) + n
	}
	flush()
	return out
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

func isChineseEnd(r rune) bool { return r == '。' || r == '！' || r == '？' }

// hardCut slices text every limit runes, stepping back overlapRunes after
// each cut so neighbouring chunks share context.
func hardCut(text string, limit int) []string {
	runes := []rune(text)
	if len(runes) <= limit {
		return []string{text}
	}
	overlap := overlapRunes
	if limit <= overlap {
		overlap = limit / 2
	}
	var out []string
	for start := 0; start < len(runes); {
		end := min(start+limit, len(runes))
		out = append(out, string(runes[start:end]))
		if end == len(runes) {
			break
		}
		start = end - overlap
	}
	return out
}

// sentences splits text after sentence-ending punctuation. A '.' inside a
// word or number (no following space) does not end a sentence, while the
// Chinese terminators end one without needing a following space.
func sentences(text string) []string {
	runes := []rune(text)
	var out []string
	start := 0
	emit := func(end int) {
		if s := strings.TrimSpace(string(runes[start:end])); s != "" {
			out = append(out, s)
		}
		start = end
		// Skip the whitespace that separated the sentences.
		for start < len(runes) && unicode.IsSpace(runes[start]) {
			start++
		}
	}
	for i, r := range runes {
		if !isTerminator(r) {
			continue
		}
		j := i + 1
		// Keep closing quotes and brackets with the sentence they close.
		for j < len(runes) && isClosing(runes[j]) {
			j++
		}
		if j == len(runes) {
			continue // handled by the final emit
		}
		next := runes[j]
		switch {
		case isChineseEnd(r):
			if isTerminator(next) {
				continue // "！？" stays one ending
			}
			emit(j)
		case unicode.IsSpace(next):
			emit(j)
		}
	}
	emit(len(runes))
	return out
}

func isTerminator(r rune) bool {
	switch r {
	case '.', '!', '?', '。', '！', '？':
		return true
	}
	return false
}

func isClosing(r rune) bool {
	switch r {
	case '"', '\'', '”', '’', '」', '』', ')', ']', '}', '）', '】', '》':
		return true
	}
	return false
}
