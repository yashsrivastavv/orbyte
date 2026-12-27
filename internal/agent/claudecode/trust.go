package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// ConfigPath is Claude Code's own config file, which records the folders you
// trust: $CLAUDE_CONFIG_DIR/.claude.json, else ~/.claude.json.
func ConfigPath() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude.json")
}

// TrustFolder records in Claude Code's config that dir is trusted, as
// choosing "Yes, I trust this folder" would, so an agent Orbyte starts there
// does not wait at that prompt. Orbyte calls it only for worktrees it made
// for a repository you chose (and for Core's folder).
//
// Claude Code does not reliably carry trust from a parent folder to new
// subfolders, so each worktree gets its own entry. Every other setting in
// the file is kept as it was, in its order. If Claude Code has never run
// (no config yet), nothing is written: it asks for sign-in first anyway.
func TrustFolder(config, dir string) error {
	if config == "" || dir == "" {
		return nil
	}
	dirs := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		dirs = append(dirs, real) // Claude may key it either way (macOS /private/...)
	}
	if filepath.Separator != '/' {
		for _, d := range dirs {
			dirs = append(dirs, filepath.ToSlash(d)) // on Windows it keys folders as C:/...
		}
	}
	// Claude Code rewrites this file itself; if it changes between our read
	// and our write, read again rather than overwrite its change.
	for attempt := 0; attempt < 5; attempt++ {
		before, err := os.Stat(config)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		data, err := os.ReadFile(config)
		if err != nil {
			return err
		}
		out, changed, err := withTrust(data, dirs)
		if err != nil {
			return fmt.Errorf("%s: %w", config, err)
		}
		if !changed {
			return nil
		}
		tmp, err := os.CreateTemp(filepath.Dir(config), ".claude.json.orbyte-*")
		if err != nil {
			return err
		}
		_, werr := tmp.Write(out)
		cerr := tmp.Close()
		if werr == nil {
			werr = cerr
		}
		if werr == nil {
			werr = os.Chmod(tmp.Name(), before.Mode().Perm())
		}
		if werr != nil {
			os.Remove(tmp.Name())
			return werr
		}
		if now, err := os.Stat(config); err != nil || !now.ModTime().Equal(before.ModTime()) || now.Size() != before.Size() {
			os.Remove(tmp.Name())
			time.Sleep(time.Duration(20*(attempt+1)) * time.Millisecond)
			continue
		}
		if err := os.Rename(tmp.Name(), config); err != nil {
			os.Remove(tmp.Name())
			return err
		}
		return nil
	}
	return errors.New("Claude Code kept changing its config; try again")
}

// withTrust sets projects[dir].hasTrustDialogAccepted for each dir, keeping
// every other key and the order of keys.
func withTrust(data []byte, dirs []string) ([]byte, bool, error) {
	root, err := decodeObject(data)
	if err != nil {
		return nil, false, err
	}
	projects := object{}
	if raw, ok := root.get("projects"); ok {
		if projects, err = decodeObject(raw); err != nil {
			return nil, false, fmt.Errorf("projects: %w", err)
		}
	}
	changed := false
	for _, d := range dirs {
		entry := object{}
		if raw, ok := projects.get(d); ok {
			if entry, err = decodeObject(raw); err != nil {
				return nil, false, fmt.Errorf("projects[%s]: %w", d, err)
			}
		}
		if raw, ok := entry.get("hasTrustDialogAccepted"); ok && bytes.Equal(bytes.TrimSpace(raw), []byte("true")) {
			continue
		}
		entry.set("hasTrustDialogAccepted", json.RawMessage("true"))
		b, err := entry.encode()
		if err != nil {
			return nil, false, err
		}
		projects.set(d, b)
		changed = true
	}
	if !changed {
		return data, false, nil
	}
	b, err := projects.encode()
	if err != nil {
		return nil, false, err
	}
	root.set("projects", b)
	out, err := root.encode()
	if err != nil {
		return nil, false, err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, out, "", "  "); err != nil {
		return nil, false, err
	}
	pretty.WriteByte('\n')
	return pretty.Bytes(), true, nil
}

// object is a JSON object that keeps its keys in order.
type object struct {
	keys []string
	vals map[string]json.RawMessage
}

func (o *object) get(k string) (json.RawMessage, bool) {
	v, ok := o.vals[k]
	return v, ok
}

func (o *object) set(k string, v json.RawMessage) {
	if o.vals == nil {
		o.vals = map[string]json.RawMessage{}
	}
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o object) encode() (json.RawMessage, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(o.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func decodeObject(data []byte) (object, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return object{}, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return object{}, errors.New("not a JSON object")
	}
	o := object{vals: map[string]json.RawMessage{}}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return object{}, err
		}
		k, ok := tok.(string)
		if !ok {
			return object{}, errors.New("bad key")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return object{}, err
		}
		o.set(k, v)
	}
	if _, err := dec.Token(); err != nil {
		return object{}, err
	}
	return o, nil
}
