package files

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func stripSpace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestSplitHeadingInsideCodeFence(t *testing.T) {
	text := "# Real\n" +
		"Intro text.\n\n" +
		"```\n# Fake\ncode line\n```\n\n" +
		"## Sub\n" +
		"More text here.\n"
	chunks := split(text)
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	for _, c := range chunks {
		if utf8.RuneCountInString(c) > maxChunkRunes {
			t.Fatalf("chunk over limit: %d runes", utf8.RuneCountInString(c))
		}
		firstLine, _, _ := strings.Cut(c, "\n")
		if firstLine == "# Fake" || strings.Contains(firstLine, "# Fake") {
			t.Errorf("code fence line treated as heading in chunk %q", c)
		}
	}
	var subChunk string
	for _, c := range chunks {
		if strings.Contains(c, "More text here.") {
			subChunk = c
		}
	}
	if subChunk == "" {
		t.Fatal("chunk with body text not found")
	}
	if first, _, _ := strings.Cut(subChunk, "\n"); first != "# Real > ## Sub" {
		t.Errorf("sub chunk prefix = %q, want heading path", first)
	}
	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, "# Fake") || !strings.Contains(joined, "code line") {
		t.Errorf("fenced code content lost: %q", joined)
	}
}

func TestSplitLongChineseParagraph(t *testing.T) {
	sentence := strings.Repeat("知识库把文档切成小块再做向量检索。", 4) // 72 runes, no spaces
	text := strings.Repeat(sentence, 40)               // ~2880 runes, several chunks
	chunks := splitPlain(text)
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks, want at least 2", len(chunks))
	}
	for i, c := range chunks {
		if n := utf8.RuneCountInString(c); n > maxChunkRunes {
			t.Errorf("chunk %d has %d runes, over limit", i, n)
		}
		if !utf8.ValidString(c) {
			t.Errorf("chunk %d is not valid UTF-8", i)
		}
	}
	// Sentence packing must neither drop nor duplicate content.
	if joined := strings.Join(chunks, ""); stripSpace(joined) != stripSpace(text) {
		t.Error("joined chunks differ from the original text")
	}
}

func TestSplitContentPreservation(t *testing.T) {
	var paras []string
	for i := range 12 {
		paras = append(paras, strings.Repeat("这是第"+strings.Repeat("一", i+1)+"段。", 30))
	}
	text := strings.Join(paras, "\n\n")
	chunks := splitPlain(text)
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	for i, c := range chunks {
		if n := utf8.RuneCountInString(c); n > maxChunkRunes {
			t.Errorf("chunk %d has %d runes, over limit", i, n)
		}
	}
	if stripSpace(strings.Join(chunks, "")) != stripSpace(text) {
		t.Error("content not preserved")
	}
}

func TestSplitHardCutOverlap(t *testing.T) {
	text := strings.Repeat("字", 4000) // one sentence with no terminator
	chunks := splitPlain(text)
	if len(chunks) != 3 {
		t.Fatalf("got %d chunks, want 3", len(chunks))
	}
	for i, c := range chunks {
		if n := utf8.RuneCountInString(c); n > maxChunkRunes {
			t.Errorf("chunk %d has %d runes, over limit", i, n)
		}
	}
	// Neighbours share exactly the overlap, and removing it rebuilds the text.
	runes := []rune(text)
	var rebuilt []rune
	rebuilt = append(rebuilt, []rune(chunks[0])...)
	for _, c := range chunks[1:] {
		r := []rune(c)
		rebuilt = append(rebuilt, r[overlapRunes:]...)
	}
	if string(rebuilt) != string(runes) {
		t.Error("hard-cut chunks do not rebuild the original")
	}
}

func TestSplitHugeHeadingRespectsLimit(t *testing.T) {
	text := "# " + strings.Repeat("题", 2000) + "\n正文内容在这里，足够形成一个块。\n"
	for i, c := range split(text) {
		if n := utf8.RuneCountInString(c); n > maxChunkRunes {
			t.Errorf("chunk %d has %d runes, over limit", i, n)
		}
	}
}

func TestSplitWhitespaceOnly(t *testing.T) {
	if chunks := split("  \n\n\t "); len(chunks) != 0 {
		t.Errorf("whitespace-only input gave %d chunks, want 0", len(chunks))
	}
	if chunks := splitPlain(""); len(chunks) != 0 {
		t.Errorf("empty input gave %d chunks, want 0", len(chunks))
	}
}
