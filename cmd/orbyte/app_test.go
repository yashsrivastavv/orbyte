package main

import (
	"strings"
	"testing"
)

func TestDesktopEntry(t *testing.T) {
	e := desktopEntry("/home/yash/My Tools/orbyte")
	if !strings.Contains(e, `Exec="/home/yash/My Tools/orbyte" app`) || !strings.Contains(e, "StartupWMClass=ORBYTE") {
		t.Fatalf("entry:\n%s", e)
	}
	if got := desktopExecQuote(`/opt/a$b"c`); got != `"/opt/a\$b\"c"` {
		t.Fatalf("quote %s", got)
	}
	if got := desktopExecQuote("/usr/local/bin/orbyte"); got != "/usr/local/bin/orbyte" {
		t.Fatalf("plain path quoted: %s", got)
	}
}
