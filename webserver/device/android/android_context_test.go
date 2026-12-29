package android

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScreencapWithTimeoutTimesOut(t *testing.T) {
	d := &AndroidDevice{
		serial: "test",
		shellStreamFn: func(ctx context.Context, command string) (net.Conn, error) {
			require.Equal(t, "screencap -p", command)
			client, server := net.Pipe()
			t.Cleanup(func() { _ = server.Close() })
			if deadline, ok := ctx.Deadline(); ok {
				require.NoError(t, client.SetDeadline(deadline))
			}
			return client, nil
		},
	}

	start := time.Now()
	_, err := d.screencapWithTimeout(50 * time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "screencap timed out")
	assert.Less(t, time.Since(start), time.Second)
}

func TestScreencapWithTimeoutDecodesImage(t *testing.T) {
	var encoded bytes.Buffer
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	src.Set(0, 0, color.RGBA{R: 255, A: 255})
	require.NoError(t, png.Encode(&encoded, src))

	d := &AndroidDevice{
		serial: "test",
		shellStreamFn: func(ctx context.Context, command string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				_, _ = server.Write(encoded.Bytes())
			}()
			return client, nil
		},
	}

	img, err := d.screencapWithTimeout(time.Second)
	require.NoError(t, err)
	assert.Equal(t, image.Pt(2, 2), img.Bounds().Size())
}

func TestSyncReadFileHonorsContextTimeout(t *testing.T) {
	path := "/data/local/tmp/screen.png"
	d := &AndroidDevice{
		serial: "test",
		syncConnFn: func(ctx context.Context) (net.Conn, error) {
			client, server := net.Pipe()
			if deadline, ok := ctx.Deadline(); ok {
				require.NoError(t, client.SetDeadline(deadline))
			}
			requestLen := 4 + 4 + len(path)
			go func() {
				defer server.Close()
				request := make([]byte, requestLen)
				if _, err := io.ReadFull(server, request); err != nil {
					return
				}
				<-ctx.Done()
			}()
			return client, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := d.syncReadFile(ctx, path)
	require.Error(t, err)
}

func TestSyncReadFileReadsData(t *testing.T) {
	path := "/data/local/tmp/screen.png"
	payload := []byte("png-data")
	d := &AndroidDevice{
		serial: "test",
		syncConnFn: func(ctx context.Context) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				requestLen := 4 + 4 + len(path)
				request := make([]byte, requestLen)
				if _, err := io.ReadFull(server, request); err != nil {
					return
				}
				writeSyncFrame(server, "DATA", payload)
				writeSyncFrame(server, "DONE", nil)
			}()
			return client, nil
		},
	}

	got, err := d.syncReadFile(context.Background(), path)
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

func TestSyncPushWritesData(t *testing.T) {
	path := "/data/local/tmp/yadb"
	payload := []byte("binary")
	var gotArg string
	var gotData []byte
	d := &AndroidDevice{
		serial: "test",
		syncConnFn: func(ctx context.Context) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				cmd, arg := readSyncFrame(server)
				require.Equal(t, "SEND", cmd)
				gotArg = string(arg)
				for {
					cmd, data := readSyncFrame(server)
					switch cmd {
					case "DATA":
						gotData = append(gotData, data...)
					case "DONE":
						_, _ = server.Write(append([]byte("OKAY"), make([]byte, 4)...))
						return
					default:
						return
					}
				}
			}()
			return client, nil
		},
	}

	require.NoError(t, d.syncPush(context.Background(), path, payload, 0755))
	assert.Equal(t, "/data/local/tmp/yadb,33261", gotArg)
	assert.Equal(t, payload, gotData)
}

func writeSyncFrame(w io.Writer, cmd string, payload []byte) {
	var header [8]byte
	copy(header[:4], cmd)
	binary.LittleEndian.PutUint32(header[4:], uint32(len(payload)))
	_, _ = w.Write(header[:])
	if len(payload) > 0 {
		_, _ = w.Write(payload)
	}
}

func readSyncFrame(r io.Reader) (string, []byte) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return "", nil
	}
	cmd := string(header[:4])
	length := binary.LittleEndian.Uint32(header[4:])
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return cmd, nil
		}
	}
	return cmd, payload
}
