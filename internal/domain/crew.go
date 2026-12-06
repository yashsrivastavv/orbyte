package domain

import (
	"fmt"
	"strings"
)

// defaultNames are the names handed out per role, in order. A name already in
// use by a live session is skipped; once a list is used up, names get a number.
var defaultNames = map[Role][]string{
	RoleCore:   {"Core"},
	RoleDev:    {"Forge", "Anvil", "Atlas", "Bolt", "Rivet"},
	RoleQA:     {"Sentry", "Probe", "Warden"},
	RoleReview: {"Lens", "Prism", "Optic"},
}

// NextName picks the first default name for role that no live session uses.
func NextName(role Role, live []Session) string {
	taken := map[string]bool{}
	for _, s := range live {
		if !s.Terminated {
			taken[strings.ToLower(s.Name)] = true
		}
	}
	names := defaultNames[role]
	if len(names) == 0 {
		names = defaultNames[RoleDev]
	}
	for _, n := range names {
		if !taken[strings.ToLower(n)] {
			return n
		}
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s-%d", names[0], i)
		if !taken[strings.ToLower(n)] {
			return n
		}
	}
}

// ValidateName checks a crew name chosen by the user.
func ValidateName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return "", fmt.Errorf("name is empty")
	}
	if len(n) > 32 {
		return "", fmt.Errorf("name is longer than 32 characters")
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("name contains control characters")
		}
		// Names are typed in commands (orbyte send <name>) and @mentions.
		if strings.ContainsRune(`/\"'`+"`"+`$;|&<>*?`, r) {
			return "", fmt.Errorf("name can't contain %q; use letters, digits, spaces, - _ or .", r)
		}
	}
	if strings.HasPrefix(n, "-") || strings.HasPrefix(n, ".") {
		return "", fmt.Errorf("name can't start with %q", n[:1])
	}
	return n, nil
}
