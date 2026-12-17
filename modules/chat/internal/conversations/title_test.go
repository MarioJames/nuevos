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
