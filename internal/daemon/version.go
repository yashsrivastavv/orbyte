package daemon

import (
	"runtime/debug"
	"strings"
)

// When Version was not stamped at build time (a plain `go build`), name the
// build after what Go recorded: the module version for `go install ...@v0.3.3`,
// otherwise the commit it was built from, such as "dev+9c1688e" (with
// "-dirty" when there were uncommitted changes). "dev" stays in the name so
// in-app updates leave source builds alone.
func init() {
	if Version != "0.0.1-dev" {
		return
	}
	if v := buildVersion(); v != "" {
		Version = v
	}
}

func buildVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	if v := bi.Main.Version; strings.HasPrefix(v, "v") && !strings.Contains(v, "devel") && !strings.Contains(v, "-0.") {
		return strings.TrimPrefix(v, "v") // a tagged go install
	}
	var rev, dirty string
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if len(rev) >= 7 {
		return "dev+" + rev[:7] + dirty
	}
	return ""
}
