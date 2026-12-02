package tmux

import (
	"strings"
	"testing"
)

func TestSuggestedDraft(t *testing.T) {
	rule := strings.Repeat("─", 60)
	typed := rule + "\n\x1b[39m❯ yes, compare them\n" + rule + "\n"
	sugg := rule + "\n❯ \x1b[7my\x1b[27m\x1b[2mes, compare Atlas and Anvil first\x1b[22m\n" + rule + "\n"
	grey := rule + "\n❯ \x1b[38;5;244myes, compare Atlas and Anvil first\x1b[39m\n" + rule + "\n"
	if SuggestedDraft(typed) {
		t.Error("typed text taken for a suggestion")
	}
	if !SuggestedDraft(sugg) || !SuggestedDraft(grey) {
		t.Error("a grey suggestion was taken for typed text")
	}
}
