package domain

import "testing"

func TestValidateNameRefusesShellAndPathCharacters(t *testing.T) {
	for _, bad := range []string{"../../etc", "a/b", "-x", ".hidden", `Bob"`, "Ann;rm", "$HOME"} {
		if _, err := ValidateName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, ok := range []string{"Ada", "Ada 2", "qa-bot", "dev_1", "Dr. Who"} {
		if _, err := ValidateName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
}
