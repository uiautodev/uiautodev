package android

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// The Android sync service protocol is a small stream protocol exposed by adb
// ("sync:"). The adbkit file helpers do not accept a context, so this file
// implements the operations used by yadb fallbacks on top of a context-bound
// connection opened through adbkit: OpenSocketContext applies ctx's deadline to
// the connection and closes it when ctx is canceled.

const (
	syncDataMaxChunk = 65536
	syncMaxFileBytes = 64 << 20
)

func (d *AndroidDevice) openSyncConn(ctx context.Context) (net.Conn, error) {
	if d.syncConnFn != nil {
		return d.syncConnFn(ctx)
	}
	return d.getAdbkitDevice().OpenSocketContext(ctx, "sync:")
}

func syncContextError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return err
}

func writeSyncCommand(conn net.Conn, cmd, arg string) error {
	payload := make([]byte, 0, len(cmd)+4+len(arg))
	payload = append(payload, cmd...)
	var length [4]byte
	binary.LittleEndian.PutUint32(length[:], uint32(len(arg)))
	payload = append(payload, length[:]...)
	payload = append(payload, arg...)
	_, err := conn.Write(payload)
	return err
}

func readSyncError(conn net.Conn) error {
	var lengthBuf [4]byte
	if _, err := io.ReadFull(conn, lengthBuf[:]); err != nil {
		return err
	}
	length := binary.LittleEndian.Uint32(lengthBuf[:])
	if length > 1<<20 {
		return fmt.Errorf("sync error message too large: %d", length)
	}
	message := make([]byte, length)
	if _, err := io.ReadFull(conn, message); err != nil {
		return err
	}
	return errors.New(string(message))
}

// syncStat returns the size of path on the device.
func (d *AndroidDevice) syncStat(ctx context.Context, path string) (uint32, error) {
	conn, err := d.openSyncConn(ctx)
	if err != nil {
		return 0, syncContextError(ctx, err)
	}
	defer conn.Close()

	if err := writeSyncCommand(conn, "STAT", path); err != nil {
		return 0, syncContextError(ctx, err)
	}
	var reply [4]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return 0, syncContextError(ctx, err)
	}
	switch string(reply[:]) {
	case "STAT":
		var data [12]byte
		if _, err := io.ReadFull(conn, data[:]); err != nil {
			return 0, syncContextError(ctx, err)
		}
		mode := binary.LittleEndian.Uint32(data[0:4])
		size := binary.LittleEndian.Uint32(data[4:8])
		if mode == 0 {
			return 0, fmt.Errorf("ENOENT, no such file or directory '%s'", path)
		}
		return size, nil
	case "FAIL":
		return 0, syncContextError(ctx, readSyncError(conn))
	default:
		return 0, fmt.Errorf("unexpected sync reply: %s, expected STAT or FAIL", string(reply[:]))
	}
}

// syncPush writes data to path on the device.
func (d *AndroidDevice) syncPush(ctx context.Context, path string, data []byte, mode uint32) error {
	conn, err := d.openSyncConn(ctx)
	if err != nil {
		return syncContextError(ctx, err)
	}
	defer conn.Close()

	if mode == 0 {
		mode = 0o644
	}
	arg := fmt.Sprintf("%s,%d", path, mode|0o100000)
	if err := writeSyncCommand(conn, "SEND", arg); err != nil {
		return syncContextError(ctx, err)
	}
	for offset := 0; offset < len(data); {
		end := min(offset+syncDataMaxChunk, len(data))
		chunk := data[offset:end]
		var header [8]byte
		copy(header[:4], "DATA")
		binary.LittleEndian.PutUint32(header[4:], uint32(len(chunk)))
		if _, err := conn.Write(header[:]); err != nil {
			return syncContextError(ctx, err)
		}
		if _, err := conn.Write(chunk); err != nil {
			return syncContextError(ctx, err)
		}
		offset = end
	}
	var done [8]byte
	copy(done[:4], "DONE")
	binary.LittleEndian.PutUint32(done[4:], 0)
	if _, err := conn.Write(done[:]); err != nil {
		return syncContextError(ctx, err)
	}
	var reply [4]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return syncContextError(ctx, err)
	}
	switch string(reply[:]) {
	case "OKAY":
		var trailing [4]byte
		if _, err := io.ReadFull(conn, trailing[:]); err != nil {
			return syncContextError(ctx, err)
		}
		return nil
	case "FAIL":
		return syncContextError(ctx, readSyncError(conn))
	default:
		return fmt.Errorf("unexpected sync reply: %s, expected OKAY or FAIL", string(reply[:]))
	}
}

// syncReadFile returns the content of path on the device.
func (d *AndroidDevice) syncReadFile(ctx context.Context, path string) ([]byte, error) {
	conn, err := d.openSyncConn(ctx)
	if err != nil {
		return nil, syncContextError(ctx, err)
	}
	defer conn.Close()

	if err := writeSyncCommand(conn, "RECV", path); err != nil {
		return nil, syncContextError(ctx, err)
	}
	var out bytes.Buffer
	for {
		var reply [4]byte
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			return nil, syncContextError(ctx, err)
		}
		switch string(reply[:]) {
		case "DATA":
			var lengthBuf [4]byte
			if _, err := io.ReadFull(conn, lengthBuf[:]); err != nil {
				return nil, syncContextError(ctx, err)
			}
			length := int64(binary.LittleEndian.Uint32(lengthBuf[:]))
			if length > syncMaxFileBytes || int64(out.Len())+length > syncMaxFileBytes {
				return nil, fmt.Errorf("sync file is larger than %d bytes", syncMaxFileBytes)
			}
			if _, err := io.CopyN(&out, conn, length); err != nil {
				return nil, syncContextError(ctx, err)
			}
		case "DONE":
			var trailing [4]byte
			if _, err := io.ReadFull(conn, trailing[:]); err != nil {
				return nil, syncContextError(ctx, err)
			}
			return out.Bytes(), nil
		case "FAIL":
			return nil, syncContextError(ctx, readSyncError(conn))
		default:
			return nil, fmt.Errorf("unexpected sync reply: %s, expected DATA, DONE or FAIL", string(reply[:]))
		}
	}
}
