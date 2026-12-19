package core

import "context"

// ScreenStreamCodec selects the frame encoding requested by a screen stream
// client. Clients that cannot decode video ask for jpeg frames; an empty value
// keeps the historical JPEG stream for older clients.
type ScreenStreamCodec string

const (
	ScreenStreamCodecH264 ScreenStreamCodec = "h264"
	ScreenStreamCodecHEVC ScreenStreamCodec = "hevc"
	ScreenStreamCodecJPEG ScreenStreamCodec = "jpeg"
)

type screenStreamCodecKey struct{}

func WithScreenStreamCodec(ctx context.Context, codec ScreenStreamCodec) context.Context {
	return context.WithValue(ctx, screenStreamCodecKey{}, codec)
}

func ScreenStreamCodecFromContext(ctx context.Context) ScreenStreamCodec {
	codec, _ := ctx.Value(screenStreamCodecKey{}).(ScreenStreamCodec)
	return codec
}

type screenStreamBitrateKey struct{}

func WithScreenStreamBitrate(ctx context.Context, bitrate uint64) context.Context {
	return context.WithValue(ctx, screenStreamBitrateKey{}, bitrate)
}

func ScreenStreamBitrateFromContext(ctx context.Context) uint64 {
	bitrate, _ := ctx.Value(screenStreamBitrateKey{}).(uint64)
	return bitrate
}
