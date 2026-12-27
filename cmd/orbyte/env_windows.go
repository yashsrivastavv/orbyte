package main

import (
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/sys"
)

// shellEnv is the environment you would get by starting Orbyte afresh, with
// the ORBYTE_ variables of this one kept.
func shellEnv(base []string) ([]string, error) {
	env, err := sys.UserEnv()
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		have[strings.ToUpper(k)] = true
	}
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(strings.ToUpper(k), "ORBYTE_") && !have[strings.ToUpper(k)] {
			env = append(env, kv)
		}
	}
	return env, nil
}
