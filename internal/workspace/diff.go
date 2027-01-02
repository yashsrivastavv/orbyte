package workspace

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// DiffLine is one line of a hunk. Kind is " " (unchanged), "+" or "-". Old
// and New are its line numbers on each side (0: it is not on that side).
type DiffLine struct {
	Kind string `json:"k"`
	Old  int    `json:"o,omitempty"`
	New  int    `json:"n,omitempty"`
	Text string `json:"t"`
}

// Hunk is one changed stretch of a file with the lines around it.
type Hunk struct {
	Section string     `json:"section,omitempty"` // the function or heading git names
	Lines   []DiffLine `json:"lines"`
}

// FileDiff is one file's changes.
type FileDiff struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"` // renamed or copied from
	Status  string `json:"status"`            // added, deleted, renamed, modified
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
	// Cut: the file has more changed lines than are sent at once.
	Cut   bool   `json:"cut,omitempty"`
	Hunks []Hunk `json:"hunks,omitempty"`
	// Sig changes when this file's changes do, so a file you ticked as seen
	// shows up again once the agent changes it.
	Sig string `json:"sig"`
}

// Diff is everything an agent changed, as one comparison.
type Diff struct {
	Head  string     `json:"head"`
	Base  string     `json:"base,omitempty"`
	Files []FileDiff `json:"files"`
	// Cut: there are more files than are sent at once.
	Cut bool `json:"cut,omitempty"`
}

// DiffOptions narrow a diff.
type DiffOptions struct {
	Target  string // the branch the work merges into
	Since   string // only what came after this commit, when it is on HEAD's history
	Path    string // one file only
	Context int    // unchanged lines around each change (default 3)
}

const (
	maxDiffFiles     = 300
	maxDiffFileLines = 4000
	maxDiffLines     = 30000 // all files together
	maxDiffLineLen   = 2000
)

// DiffTo is what the agent changed in dir, committed or not, new files
// included, compared with where its work started. What a merge brought onto
// the branch (the latest release, say) is not its work and is left out, as in
// ChangesTo.
func DiffTo(ctx context.Context, dir string, o DiffOptions) (Diff, error) {
	head, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return Diff{}, err
	}
	d := Diff{Head: head, Files: []FileDiff{}}
	base := diffBase(ctx, dir, o.Target, o.Since)
	if base == "" {
		return d, nil
	}
	d.Base = base
	// New files git does not track yet are shown too. A copy of the index
	// lists them (intent to add: nothing is written to the repository), so the
	// agent's own index stays as it is.
	env := os.Environ()
	if idx, done := indexWithNew(ctx, dir); idx != "" {
		defer done()
		env = append(env, "GIT_INDEX_FILE="+idx)
	}
	if o.Context <= 0 {
		o.Context = 3
	}
	args := []string{"-C", dir, "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/", "--find-renames", "--ignore-submodules=dirty", fmt.Sprintf("--unified=%d", min(o.Context, 2000)), base, "--"}
	if o.Path != "" {
		args = append(args, ":(top,literal)"+o.Path)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = env
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.StdoutPipe()
	if err != nil {
		return d, err
	}
	if err := cmd.Start(); err != nil {
		return d, err
	}
	perr := parseDiff(out, &d)
	_, _ = io.Copy(io.Discard, out)
	if err := cmd.Wait(); err != nil {
		return d, fmt.Errorf("git diff: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	return d, perr
}

// diffBase is the commit (or tree) the agent's work is compared with: where
// it left target, moved on by every merge that brought other work in.
func diffBase(ctx context.Context, dir, target, since string) string {
	commit := func(ref string) string {
		out, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err != nil {
			return ""
		}
		return out
	}
	ancestor := func(a, b string) bool {
		_, err := git(ctx, dir, "merge-base", "--is-ancestor", a, b)
		return err == nil
	}
	refs := []string{}
	if target != "" {
		refs = append(refs, "origin/"+target, target)
	} else if def := DefaultBranch(ctx, dir); def != "" {
		refs = append(refs, "origin/"+def, def)
	}
	base := ""
	for _, ref := range refs {
		if commit(ref) == "" {
			continue
		}
		if mb, err := git(ctx, dir, "merge-base", "HEAD", ref); err == nil && mb != "" {
			base = mb
			break
		}
	}
	if since != "" && !strings.HasPrefix(since, "-") {
		if c := commit(since); c != "" && ancestor(c, "HEAD") {
			base = c
		}
	}
	if base == "" {
		return ""
	}
	// Merges since then, oldest first: the other side of each is the new
	// start when it contains the old one; otherwise the two are merged without
	// the agent's work (a tree only, nothing is written to a branch).
	out, err := git(ctx, dir, "rev-list", "--merges", "--first-parent", "--reverse", "--parents", "HEAD", "^"+base)
	if err != nil || out == "" {
		return base
	}
	tip := base // the last commit base stands for
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		for _, p := range f[2:] {
			if ancestor(p, tip) {
				continue
			}
			if base == tip && ancestor(tip, p) {
				base, tip = p, p
				continue
			}
			if base != tip {
				continue // already a merged tree: git merges commits only
			}
			if t, err := git(ctx, dir, "merge-tree", "--write-tree", "--no-messages", tip, p); err == nil && !strings.Contains(t, "\n") {
				base = t
			}
		}
	}
	return base
}

// indexWithNew is a copy of dir's index that also lists its new, not ignored
// files. done removes it.
func indexWithNew(ctx context.Context, dir string) (string, func()) {
	path, err := git(ctx, dir, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", nil
	}
	tmp, err := os.MkdirTemp("", "orbyte-diff-")
	if err != nil {
		return "", nil
	}
	done := func() { _ = os.RemoveAll(tmp) }
	idx := filepath.Join(tmp, "index")
	if err := os.WriteFile(idx, raw, 0o600); err != nil {
		done()
		return "", nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "add", "--all", "--intent-to-add")
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+idx)
	if err := cmd.Run(); err != nil {
		done()
		return "", nil
	}
	return idx, done
}

var hunkRE = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@ ?(.*)$`)

// parseDiff reads git's unified diff into d.
func parseDiff(r io.Reader, d *Diff) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var f *FileDiff
	sum := fnv.New64a()
	total, shown := 0, 0
	oldLeft, newLeft, oldNo, newNo := 0, 0, 0, 0
	flush := func() {
		if f == nil {
			return
		}
		f.Sig = strconv.FormatUint(sum.Sum64(), 36)
		if f.Status == "" {
			f.Status = "modified"
		}
		if len(d.Files) < maxDiffFiles {
			d.Files = append(d.Files, *f)
		} else {
			d.Cut = true
		}
		f = nil
	}
	for {
		line, err := readLine(br)
		if err == io.EOF {
			flush()
			return nil
		}
		if err != nil {
			flush()
			return err
		}
		if f != nil && (oldLeft > 0 || newLeft > 0) && line != "" || (oldLeft > 0 && newLeft > 0 && line == "") {
			kind, text := " ", ""
			if line != "" {
				kind, text = line[:1], strings.TrimSuffix(line[1:], "\r")
			}
			dl := DiffLine{Kind: kind, Text: text}
			switch kind {
			case "+":
				dl.New = newNo
				newNo++
				newLeft--
				f.Added++
			case "-":
				dl.Old = oldNo
				oldNo++
				oldLeft--
				f.Deleted++
			case " ":
				dl.Old, dl.New = oldNo, newNo
				oldNo++
				newNo++
				oldLeft--
				newLeft--
			default:
				continue // "\ No newline at end of file"
			}
			if kind != " " {
				_, _ = io.WriteString(sum, line+"\n")
			}
			if shown >= maxDiffFileLines || total >= maxDiffLines {
				f.Cut = true
				continue
			}
			shown++
			total++
			h := &f.Hunks[len(f.Hunks)-1]
			h.Lines = append(h.Lines, dl)
			continue
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			sum = fnv.New64a()
			f = &FileDiff{Path: gitHeaderPath(strings.TrimPrefix(line, "diff --git "))}
			shown, oldLeft, newLeft = 0, 0, 0
			_, _ = io.WriteString(sum, line+"\n")
		case f == nil:
		case strings.HasPrefix(line, "new file mode"):
			f.Status = "added"
		case strings.HasPrefix(line, "deleted file mode"):
			f.Status = "deleted"
		case strings.HasPrefix(line, "rename from "):
			f.Status, f.OldPath = "renamed", unquotePath(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			f.Path = unquotePath(strings.TrimPrefix(line, "rename to "))
		case strings.HasPrefix(line, "--- a/"), strings.HasPrefix(line, `--- "a/`):
			if f.Status == "deleted" {
				f.Path = strings.TrimPrefix(unquotePath(strings.TrimSuffix(line[4:], "\t")), "a/")
			}
		case strings.HasPrefix(line, "+++ b/"), strings.HasPrefix(line, `+++ "b/`):
			f.Path = strings.TrimPrefix(unquotePath(strings.TrimSuffix(line[4:], "\t")), "b/")
		case strings.HasPrefix(line, "Binary files "):
			f.Binary = true
		case strings.HasPrefix(line, "index "):
			_, _ = io.WriteString(sum, line+"\n") // a changed binary file changes here only
		default:
			if m := hunkRE.FindStringSubmatch(line); m != nil {
				n := func(s string, def int) int {
					if s == "" {
						return def
					}
					v, _ := strconv.Atoi(s)
					return v
				}
				oldNo, oldLeft, newNo, newLeft = n(m[1], 0), n(m[2], 1), n(m[3], 0), n(m[4], 1)
				f.Hunks = append(f.Hunks, Hunk{Section: m[5], Lines: []DiffLine{}})
			}
		}
	}
}

// readLine reads one line of any length, keeping its first maxDiffLineLen
// bytes (a minified file is one line of a megabyte).
func readLine(br *bufio.Reader) (string, error) {
	var b []byte
	cut := false
	for {
		part, err := br.ReadSlice('\n')
		if room := maxDiffLineLen - len(b); room >= len(part) {
			b = append(b, part...)
		} else {
			b = append(b, part[:max(room, 0)]...)
			cut = true
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && len(b) == 0 {
			return "", err
		}
		s := strings.ToValidUTF8(strings.TrimSuffix(string(b), "\n"), "\uFFFD")
		if cut {
			s += "…"
		}
		return s, nil
	}
}

// gitHeaderPath is the path in "a/x b/x" (both the same unless renamed, and
// then "rename to" follows).
func gitHeaderPath(s string) string {
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s, `" `); i > 0 {
			return strings.TrimPrefix(unquotePath(s[:i+1]), "a/")
		}
	}
	if half := len(s) / 2; half > 2 && len(s)%2 == 1 && s[half] == ' ' {
		return strings.TrimPrefix(s[:half], "a/")
	}
	if i := strings.LastIndex(s, " b/"); i >= 0 {
		return s[i+3:]
	}
	return s
}

// unquotePath undoes git's C-style quoting of unusual file names.
func unquotePath(s string) string {
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	return s
}
