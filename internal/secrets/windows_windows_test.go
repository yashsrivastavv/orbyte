package secrets

import (
	"context"
	"testing"
)

func TestCredentialManager(t *testing.T) {
	ctx, k := context.Background(), credentialManager{}
	const name = "test-only"
	defer k.Delete(ctx, name)
	if err := k.Set(ctx, name, "s3cret é"); err != nil {
		t.Fatal(err)
	}
	if v, err := k.Get(ctx, name); err != nil || v != "s3cret é" {
		t.Fatalf("%q %v", v, err)
	}
	if err := k.Delete(ctx, name); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Get(ctx, name); err != ErrNotFound {
		t.Fatal(err)
	}
}
