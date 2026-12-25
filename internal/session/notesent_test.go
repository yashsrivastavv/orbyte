package session

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

type sendSpy struct {
	Runtime
	onSend func(text string)
}

func (r sendSpy) Screen(context.Context, string) (string, error) { return "", nil }
func (r sendSpy) Send(_ context.Context, _, text string) error   { r.onSend(text); return nil }

// The agent can write a message to its transcript while Orbyte is still
// typing it: who sent it must be on record before the first key.
func TestSenderIsRecordedBeforeTyping(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	if err != nil {
		t.Fatal(err)
	}
	st.Create(ctx, domain.Session{ID: "m-1", Name: "Core", Runtime: "r", Activity: domain.ActivityActive})
	sent := false
	m := Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Runtime: sendSpy{onSend: func(text string) {
		sent = true
		s, _ := st.Get(ctx, "m-1")
		if len(s.Sent) == 0 || s.Sent[0].From != "You" || s.Sent[0].Key != domain.SentKey(text) {
			t.Errorf("not on record while typing: %+v", s.Sent)
		}
	}}}
	if _, err := m.SendFrom(ctx, "Core", "", "what is a cohort"); err != nil || !sent {
		t.Fatal(sent, err)
	}
}
