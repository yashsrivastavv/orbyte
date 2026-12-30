package session

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// Two messages at the same moment are typed one after the other: pasted
// together, one would have become part of the other.
func TestOneMessageIsTypedAtATime(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	if err != nil {
		t.Fatal(err)
	}
	st.Create(ctx, domain.Session{ID: "m-1", Name: "Core", Runtime: "one-at-a-time", Activity: domain.ActivityActive})
	var now, sent atomic.Int32
	m := Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Runtime: sendSpy{onSend: func(string) {
		if now.Add(1) > 1 {
			t.Error("typed over another message")
		}
		time.Sleep(5 * time.Millisecond)
		now.Add(-1)
		sent.Add(1)
	}}}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Send(ctx, "Core", "hello"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if sent.Load() != 8 {
		t.Errorf("%d sent", sent.Load())
	}
}
