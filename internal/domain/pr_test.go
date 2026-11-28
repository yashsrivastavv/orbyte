package domain

import "testing"

func TestMatchComment(t *testing.T) {
	cs := []ReviewComment{{ID: "comment-4727657383"}, {ID: "issuecomment-12"}, {ID: "note-9", Thread: "d1"}}
	for ref, want := range map[string]string{
		"comment-4727657383":   "comment-4727657383",
		"[comment-4727657383]": "comment-4727657383",
		"4727657383":           "comment-4727657383",
		"#4727657383":          "comment-4727657383",
		"https://github.com/a/b/pull/3#discussion_r4727657383": "comment-4727657383",
		"https://github.com/a/b/pull/3#issuecomment-12":        "issuecomment-12",
		"https://gitlab.x/a/b/-/merge_requests/7#note_9":       "note-9",
	} {
		if got, ok := MatchComment(cs, ref); !ok || got.ID != want {
			t.Errorf("%q: got %q %v", ref, got.ID, ok)
		}
	}
	if _, ok := MatchComment(cs, "comment-1"); ok {
		t.Error("unknown id matched")
	}
}
