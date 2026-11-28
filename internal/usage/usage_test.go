package usage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const transcript = `{"type":"user","message":{"role":"user","content":"fix it"}}
{"type":"assistant","message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":1000,"cache_read_input_tokens":0}}}
{"type":"assistant","message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":40,"cache_creation_input_tokens":1000,"cache_read_input_tokens":0}}}
{"type":"assistant","message":{"id":"msg_2","model":"claude-sonnet-5-5","usage":{"input_tokens":3,"output_tokens":7,"cache_creation_input_tokens":0,"cache_read_input_tokens":1000}}}
{"type":"assistant","message":{"id":"msg_3","model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0}}}
not json
`

func TestParseCountsEachMessageOnce(t *testing.T) {
	u, err := Parse(strings.NewReader(transcript))
	if err != nil {
		t.Fatal(err)
	}
	if u.Input != 13 || u.Output != 47 || u.CacheWrite != 1000 || u.CacheRead != 1000 || u.Messages != 3 {
		t.Fatalf("usage %+v", u)
	}
	if strings.Join(u.Models, ",") != "claude-opus-5-5,claude-sonnet-5-5" {
		t.Fatalf("models %v", u.Models)
	}
}

func TestReadTranscriptStaysInsideRoot(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "projects", "x", "s.jsonl")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(transcript), 0o644)
	if u, err := ReadTranscript(root, p); err != nil || u.Output != 47 {
		t.Fatalf("%+v %v", u, err)
	}
	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	os.WriteFile(outside, []byte(transcript), 0o644)
	for _, bad := range []string{outside, filepath.Join(root, "..", "etc.jsonl"), filepath.Join(root, "projects", "x", "s.txt")} {
		if _, err := ReadTranscript(root, bad); err == nil {
			t.Errorf("%s should be refused", bad)
		}
	}
	link := filepath.Join(root, "link.jsonl")
	os.Symlink(outside, link)
	if _, err := ReadTranscript(root, link); err == nil {
		t.Error("a symlink out of root should be refused")
	}
}
