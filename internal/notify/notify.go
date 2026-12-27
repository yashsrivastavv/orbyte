// Package notify tells you when something needs you: a desktop notification
// on macOS or Linux, and a push to your phone through ntfy (https://ntfy.sh or
// your own server).
package notify

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Note is one notification.
type Note struct {
	Title string // "Bolt needs you"
	Body  string // "Wants to use Bash: make migrate-up"
	// Link opens when the notification is tapped (ntfy); "" for none.
	Link string
	// Urgent raises the push priority (permission prompts, failures).
	Urgent bool
	// Tag is a short ntfy tag (an emoji shortcode such as "warning").
	Tag string
	// About is the agent the note is about (for the daemon; not sent).
	About string
}

// Notifier sends notes. Its zero value sends nothing.
type Notifier struct {
	// Desktop, when it returns true, shows desktop notifications.
	Desktop func() bool
	// NtfyURL is the topic URL (https://ntfy.sh/<secret-topic>); "" is off.
	NtfyURL string
	// NtfyToken is an ntfy access token, for a protected topic.
	NtfyToken string
	HTTP      *http.Client
	Log       *slog.Logger
	// run executes a desktop command (replaced in tests).
	run func(name string, args ...string) error
}

// Send delivers n on every channel that is on. Failures are logged, never
// returned: a notification must not stop the work it reports.
func (n *Notifier) Send(ctx context.Context, note Note) {
	if n == nil {
		return
	}
	if n.Desktop != nil && n.Desktop() {
		if err := n.desktop(note); err != nil && n.Log != nil {
			n.Log.Debug("desktop notification", "err", err)
		}
	}
	if n.NtfyURL != "" {
		if err := n.push(ctx, note); err != nil && n.Log != nil {
			n.Log.Warn("ntfy push", "err", err)
		}
	}
}

func (n *Notifier) exec(name string, args ...string) error {
	if n.run != nil {
		return n.run(name, args...)
	}
	if name == "tray" {
		return nil
	}
	return exec.Command(name, args...).Run()
}

func (n *Notifier) desktop(note Note) error {
	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf("display notification %s with title %s subtitle %s",
			appleString(note.Body), appleString("Orbyte"), appleString(note.Title))
		return n.exec("osascript", "-e", script)
	case "linux":
		if _, err := exec.LookPath("notify-send"); err != nil && n.run == nil {
			return err
		}
		urgency := "normal"
		if note.Urgent {
			urgency = "critical"
		}
		return n.exec("notify-send", "--app-name=Orbyte", "--icon=orbyte", "--urgency="+urgency, note.Title, note.Body)
	case "windows":
		// The tray app shows notifications there: it asks the daemon who
		// needs you.
		return n.exec("tray")
	}
	return nil
}

// appleString quotes s as an AppleScript string literal.
func appleString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", " ")
	return `"` + s + `"`
}

func (n *Notifier) push(ctx context.Context, note Note) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.NtfyURL, bytes.NewBufferString(note.Body))
	if err != nil {
		return err
	}
	// Header values must be one line of ASCII-safe text.
	req.Header.Set("Title", headerSafe(note.Title))
	if note.Link != "" {
		req.Header.Set("Click", note.Link)
	}
	if note.Tag != "" {
		req.Header.Set("Tags", note.Tag)
	}
	if note.Urgent {
		req.Header.Set("Priority", "high")
	}
	if n.NtfyToken != "" {
		req.Header.Set("Authorization", "Bearer "+n.NtfyToken)
	}
	c := n.HTTP
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("ntfy answered %s", resp.Status)
	}
	return nil
}

func headerSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r < 0x20 || r > 0x7e:
			// ntfy decodes UTF-8 headers poorly; keep ASCII.
			if r == '·' || r == '—' || r == '–' {
				b.WriteByte('-')
			}
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// Test sends note on every channel and says what happened on each:
// "sent", "off" (not set up) or the error.
func (n *Notifier) Test(ctx context.Context, note Note) map[string]string {
	out := map[string]string{"desktop": "off", "ntfy": "off"}
	if n == nil {
		return out
	}
	if n.Desktop != nil && n.Desktop() {
		out["desktop"] = "sent"
		if err := n.desktop(note); err != nil {
			out["desktop"] = err.Error()
		}
	}
	if n.NtfyURL != "" {
		out["ntfy"] = "sent"
		if err := n.push(ctx, note); err != nil {
			out["ntfy"] = err.Error()
		}
	}
	return out
}
