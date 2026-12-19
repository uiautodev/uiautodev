package device

import (
	"context"
	"testing"
)

// TestStreamReadOnlyHook covers the seam the presence layer installs so the
// device layer knows which streams belong to observers.
func TestStreamReadOnlyHook(t *testing.T) {
	ctx := context.Background()
	SetStreamReadOnlyHook(nil)
	t.Cleanup(func() { SetStreamReadOnlyHook(nil) })

	if isReadOnlyStream(ctx) {
		t.Fatalf("streams are writable when no hook is installed")
	}
	SetStreamReadOnlyHook(func(context.Context) bool { return true })
	if !isReadOnlyStream(ctx) {
		t.Fatalf("hook was not consulted")
	}
	SetStreamReadOnlyHook(nil)
	if isReadOnlyStream(ctx) {
		t.Fatalf("clearing the hook must restore writable streams")
	}
}
