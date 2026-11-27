package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestFileStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := domain.Session{ID: "m-1", Name: "Forge", Role: domain.RoleDev, Activity: domain.ActivityStarting, CreatedAt: time.Now()}
	if err := st.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := st.Create(ctx, s); err == nil {
		t.Fatal("duplicate create should fail")
	}
	if _, err := st.Update(ctx, "m-1", func(s *domain.Session) error { s.Activity = domain.ActivityActive; return nil }); err != nil {
		t.Fatal(err)
	}
	failing := errors.New("nope")
	if _, err := st.Update(ctx, "m-1", func(s *domain.Session) error { s.Name = "X"; return failing }); !errors.Is(err, failing) {
		t.Fatalf("want fn error, got %v", err)
	}

	reopened, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Get(ctx, "m-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Activity != domain.ActivityActive || got.Name != "Forge" {
		t.Fatalf("reloaded %+v", got)
	}
	if _, err := reopened.Get(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}
