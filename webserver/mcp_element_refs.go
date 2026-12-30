package webserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// mcpElementRefRegistry remembers the elements from the latest
// list_elements_on_screen call per session, so later gestures can target an
// element by its short @eN reference instead of pixel coordinates. Refs are
// scoped to one session so another caller listing the same device cannot
// repoint them, and to the last listing: an old ref keeps the coordinates it
// was listed with, so callers must list again after the screen changed.
type mcpElementRefRegistry struct {
	mu       sync.RWMutex
	elements map[string]elementRefListing
}

// elementRefListing is the last screen listing of one session, with the store
// time used to drop listings of sessions that never listed again.
type elementRefListing struct {
	elements map[int]device.ScreenElement
	storedAt time.Time
}

// elementRefListingTTL bounds how long an unused listing keeps its memory; a
// ref that old is stale anyway and should be refreshed by listing again.
const elementRefListingTTL = 30 * time.Minute

var mcpElementRefs = &mcpElementRefRegistry{elements: make(map[string]elementRefListing)}

// elementRef formats the reference shown for one element.
func elementRef(index int) string {
	return fmt.Sprintf("@e%d", index)
}

func (r *mcpElementRefRegistry) store(key string, elements []device.ScreenElement) {
	refs := make(map[int]device.ScreenElement, len(elements))
	for _, element := range elements {
		refs[element.Index] = element
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for stale, listing := range r.elements {
		if time.Since(listing.storedAt) > elementRefListingTTL {
			delete(r.elements, stale)
		}
	}
	r.elements[key] = elementRefListing{elements: refs, storedAt: time.Now()}
}

func (r *mcpElementRefRegistry) lookup(key, ref string) (device.ScreenElement, bool) {
	index, err := strconv.Atoi(strings.TrimPrefix(ref, "@e"))
	if err != nil || !strings.HasPrefix(ref, "@e") {
		return device.ScreenElement{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	listing, ok := r.elements[key]
	if !ok {
		return device.ScreenElement{}, false
	}
	element, ok := listing.elements[index]
	return element, ok
}

// elementRefKey scopes refs to the calling session, falling back to the device
// for direct handler tests that have no session in the context.
func elementRefKey(ctx context.Context, req mcp.CallToolRequest) (string, error) {
	if session, ok := ctx.Value(mcpSessionContextKey{}).(mcpSessionContext); ok && session.SessionID != "" {
		return "session:" + session.SessionID, nil
	}
	deviceID, err := resolveMCPDeviceID(ctx, req)
	if err != nil {
		return "", err
	}
	return "device:" + deviceID, nil
}

// rejectRefWithNormalizedSpace refuses ref and width/height in one call: a ref
// already carries device pixels, and scaling it again would silently move the
// gesture on screens whose pixel size differs from the normalized space.
func rejectRefWithNormalizedSpace(req mcp.CallToolRequest) error {
	if req.GetArguments()["width"] == nil && req.GetArguments()["height"] == nil {
		return nil
	}
	return errors.New("ref and width/height are mutually exclusive: a ref already uses device pixels")
}

// elementRefPoint resolves a ref argument to the element center. It returns
// found=false when the request has no ref, so callers fall back to x/y.
func elementRefPoint(ctx context.Context, req mcp.CallToolRequest) (x, y int, ref string, found bool, err error) {
	ref, _ = req.GetArguments()["ref"].(string)
	if ref == "" {
		return 0, 0, "", false, nil
	}
	key, err := elementRefKey(ctx, req)
	if err != nil {
		return 0, 0, "", false, err
	}
	element, ok := mcpElementRefs.lookup(key, ref)
	if !ok {
		return 0, 0, "", false, fmt.Errorf("unknown element ref %q; call list_elements_on_screen again to refresh refs", ref)
	}
	return element.CenterX, element.CenterY, ref, true, nil
}
