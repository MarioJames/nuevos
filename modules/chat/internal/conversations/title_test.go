package conversations

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTitleOf(t *testing.T) {
	cn60 := strings.Repeat("中", 60)
	cn59 := strings.Repeat("中", 59)
	for _, c := range []struct{ name, message, want string }{
		{"empty", "", ""},
		{"blank lines", "\n \t\nfirst line\nsecond line", "first line"},
		{"collapsed whitespace", "  hello\t  world  ", "hello world"},
		{"sixty characters", cn60, cn60},
		{"cut chinese", cn60 + "文", cn59 + "…"},
		{"cut latin", strings.Repeat("a", 70), strings.Repeat("a", 59) + "…"},
	} {
		got := titleOf(c.message)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("%s: %q is not valid UTF-8", c.name, got)
		}
	}
}

func TestCleanTitle(t *testing.T) {
	for _, c := range []struct{ name, answer, want string }{
		{"plain", "Quarterly report", "Quarterly report"},
		{"trimmed", "  Quarterly   report  ", "Quarterly report"},
		{"double quotes", `"Quarterly report"`, "Quarterly report"},
		{"single quotes", `'Quarterly report'`, "Quarterly report"},
		{"curly quotes", "“季度报告”", "季度报告"},
		{"bracket quotes", "「季度报告」", "季度报告"},
		{"final stop", "Quarterly report.", "Quarterly report"},
		{"final full stop", "季度报告。", "季度报告"},
		{"quoted stop", `"季度报告。"`, "季度报告"},
		{"first line", "First line\nsecond line", "First line"},
		{"blank lines first", "\n\n  Title here  \nmore", "Title here"},
		{"empty", "", ""},
		{"blank", "  \n ", ""},
		{"quotes only", `""`, ""},
		{"apostrophe inside", "It's fine.", "It's fine"},
		{"unmatched quotes kept", `"Quarterly report`, `"Quarterly report`},
		{"fifty characters", strings.Repeat("中", 60), strings.Repeat("中", 50)},
	} {
		got := cleanTitle(c.answer)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("%s: %q is not valid UTF-8", c.name, got)
		}
		if len([]rune(got)) > 50 {
			t.Errorf("%s: %q has %d characters, want at most 50", c.name, got, len([]rune(got)))
		}
	}
}
