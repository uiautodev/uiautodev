package device

import (
	"context"
	"image"
)

// ContextDevice is implemented by devices that can stop blocking operations
// when the caller's context is canceled or times out. Devices that do not
// implement it fall back to their regular blocking methods.
type ContextDevice interface {
	GetScreenSizeContext(ctx context.Context) (w int, h int, err error)
	TapContext(ctx context.Context, x, y int) error
	LongPressContext(ctx context.Context, x, y, durationMs int) error
	SwipeContext(ctx context.Context, x1, y1, x2, y2, durationMs int) error
	InputTextContext(ctx context.Context, text string) error
	ClearTextContext(ctx context.Context) error
	PressKeyContext(ctx context.Context, keyName KeyName, metaState MetaState) error
	ScreenshotContext(ctx context.Context) (image.Image, error)
	GetUITreeContext(ctx context.Context) (*Node, error)
}

// ContextUITreeBackendDumper is implemented by devices that support choosing
// the UI hierarchy dump backend while honoring a caller context.
type ContextUITreeBackendDumper interface {
	GetUITreeWithBackendContext(ctx context.Context, backend UITreeBackend) (*Node, error)
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func (ed *DeviceWrapper) GetScreenSizeContext(ctx context.Context) (int, int, error) {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.GetScreenSizeContext(ctx)
	}
	if err := ctxErr(ctx); err != nil {
		return 0, 0, err
	}
	return ed.GetScreenSize()
}

func (ed *DeviceWrapper) TapContext(ctx context.Context, x, y int) error {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.TapContext(ctx, x, y)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return ed.Tap(x, y)
}

func (ed *DeviceWrapper) LongPressContext(ctx context.Context, x, y, durationMs int) error {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.LongPressContext(ctx, x, y, durationMs)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return ed.LongPress(x, y, durationMs)
}

func (ed *DeviceWrapper) SwipeContext(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.SwipeContext(ctx, x1, y1, x2, y2, durationMs)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return ed.Swipe(x1, y1, x2, y2, durationMs)
}

func (ed *DeviceWrapper) InputTextContext(ctx context.Context, text string) error {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.InputTextContext(ctx, text)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return ed.InputText(text)
}

func (ed *DeviceWrapper) ClearTextContext(ctx context.Context) error {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.ClearTextContext(ctx)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return ed.ClearText()
}

func (ed *DeviceWrapper) PressKeyContext(ctx context.Context, keyName KeyName, metaState MetaState) error {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.PressKeyContext(ctx, keyName, metaState)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return ed.PressKey(keyName, metaState)
}

func (ed *DeviceWrapper) ScreenshotContext(ctx context.Context) (image.Image, error) {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.ScreenshotContext(ctx)
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	return ed.Screenshot()
}

func (ed *DeviceWrapper) GetUITreeContext(ctx context.Context) (*Node, error) {
	if d, ok := ed.Device.(ContextDevice); ok {
		return d.GetUITreeContext(ctx)
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	return ed.GetUITree()
}

func (ed *DeviceWrapper) GetUITreeWithBackendContext(ctx context.Context, backend UITreeBackend) (*Node, error) {
	if d, ok := ed.Device.(ContextUITreeBackendDumper); ok {
		return d.GetUITreeWithBackendContext(ctx, backend)
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	return ed.GetUITreeWithBackend(backend)
}

func (ed *DeviceWrapper) DumpXMLContext(ctx context.Context) (string, error) {
	node, err := ed.GetUITreeContext(ctx)
	if err != nil {
		return "", err
	}
	return node.ToXML()
}

func (ed *DeviceWrapper) FindElementsByXpathContext(ctx context.Context, xpath string) ([]string, error) {
	node, err := ed.GetUITreeContext(ctx)
	if err != nil {
		return nil, err
	}
	xmlContent, err := node.ToXML()
	if err != nil {
		return nil, err
	}
	return FindElementsByXpath(xmlContent, xpath)
}
