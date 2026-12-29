package android

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"image"
	_ "image/png"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// yadbVersion is the version of the embedded yadb binary.
const yadbVersion = "1.1.2"

//go:embed static/yadb-v1.1.2
var yadbBinary []byte

const yadbDir = "/data/local/tmp"

// yadbRemotePath embeds yadbVersion so that bumping the embedded version always
// results in the new binary being pushed.
const yadbRemotePath = yadbDir + "/yadb-" + yadbVersion

// ensureYadbPushed pushes the embedded yadb binary to the device when it is
// missing or its size differs from the embedded version.
func (d *AndroidDevice) ensureYadbPushed() error {
	return d.ensureYadbPushedContext(context.Background())
}

func (d *AndroidDevice) ensureYadbPushedContext(ctx context.Context) error {
	if err := d.ensureFilePushedContext(ctx, yadbRemotePath, yadbBinary, 0755); err != nil {
		return errors.Wrap(err, "failed to push yadb binary")
	}
	return nil
}

// ensureFilePushed pushes data to remotePath when the device copy is missing
// or its size differs, which covers embedded helper binaries that ship with
// the app instead of being installed.
func (d *AndroidDevice) ensureFilePushed(remotePath string, data []byte, mode uint32) error {
	return d.ensureFilePushedContext(context.Background(), remotePath, data, mode)
}

func (d *AndroidDevice) ensureFilePushedContext(ctx context.Context, remotePath string, data []byte, mode uint32) error {
	if size, err := d.fileSizeContext(ctx, remotePath); err == nil && size == uint32(len(data)) {
		return nil
	}
	return d.pushFileContext(ctx, remotePath, data, mode)
}

// fileSize returns the remote file size reported by adbkit.
func (d *AndroidDevice) fileSize(path string) (uint32, error) {
	return d.fileSizeContext(context.Background(), path)
}

func (d *AndroidDevice) fileSizeContext(ctx context.Context, path string) (uint32, error) {
	if d.fileSizeFn != nil {
		return d.fileSizeFn(path)
	}
	return d.syncStat(ctx, path)
}

// pushFile writes data to remotePath through adbkit.
func (d *AndroidDevice) pushFile(path string, data []byte, mode uint32) error {
	return d.pushFileContext(context.Background(), path, data, mode)
}

func (d *AndroidDevice) pushFileContext(ctx context.Context, path string, data []byte, mode uint32) error {
	if d.pushFileFn != nil {
		return d.pushFileFn(path, data, mode)
	}
	return d.syncPush(ctx, path, data, mode)
}

// readFile pulls a remote file through adbkit.
func (d *AndroidDevice) readFile(path string) ([]byte, error) {
	return d.readFileContext(context.Background(), path)
}

func (d *AndroidDevice) readFileContext(ctx context.Context, path string) ([]byte, error) {
	if d.readFileFn != nil {
		return d.readFileFn(path)
	}
	return d.syncReadFile(ctx, path)
}

// yadbCommand builds the app_process command that runs yadb with args.
func yadbCommand(args []string) string {
	shellArgs := []string{
		"app_process",
		"-Djava.class.path=" + yadbRemotePath,
		yadbDir,
		"com.ysbing.yadb.Main",
	}
	shellArgs = append(shellArgs, args...)
	return utils.ShellJoin(shellArgs)
}

// runYadb runs yadb on the device via app_process and returns its output.
func (d *AndroidDevice) runYadb(args []string, timeoutMs int64) (string, error) {
	return d.runYadbContext(context.Background(), args, timeoutMs)
}

func (d *AndroidDevice) runYadbContext(ctx context.Context, args []string, timeoutMs int64) (string, error) {
	if err := d.ensureYadbPushedContext(ctx); err != nil {
		return "", err
	}
	return d.runShellContext(ctx, yadbCommand(args), timeoutMs)
}

// runYadbAsShellUser runs yadb as the Android shell user when adb shell is
// root, for yadb commands that interact with the clipboard service.
func (d *AndroidDevice) runYadbAsShellUser(args []string, timeoutMs int64) (string, error) {
	return d.runYadbAsShellUserContext(context.Background(), args, timeoutMs)
}

func (d *AndroidDevice) runYadbAsShellUserContext(ctx context.Context, args []string, timeoutMs int64) (string, error) {
	if err := d.ensureYadbPushedContext(ctx); err != nil {
		return "", err
	}
	return d.runShellAsShellUserContext(ctx, yadbCommand(args), timeoutMs)
}

var yadbTempSeq atomic.Uint64

// yadbTempPath returns a unique per-invocation path under yadbDir so concurrent
// calls on the same device do not overwrite each other.
func yadbTempPath(name, ext string) string {
	return fmt.Sprintf("%s/yadb_%s_%d_%d.%s", yadbDir, name, time.Now().UnixNano(), yadbTempSeq.Add(1), ext)
}

// removeRemoteFile best-effort removes a temporary file created on the device.
func (d *AndroidDevice) removeRemoteFile(path string) {
	if _, err := d.runShell("rm -f "+path, 5000); err != nil {
		slog.Warn("failed to remove yadb temp file", "path", path, "error", err)
	}
}

// screenshotByYadb captures the screen using yadb's forced screenshot.
func (d *AndroidDevice) screenshotByYadb() (image.Image, error) {
	return d.screenshotByYadbContext(context.Background())
}

func (d *AndroidDevice) screenshotByYadbContext(ctx context.Context) (image.Image, error) {
	path := yadbTempPath("screenshot", "png")
	defer d.removeRemoteFile(path)
	output, err := d.runYadbContext(ctx, []string{"-screenshot", path}, 15000)
	if err != nil {
		return nil, errors.Wrap(err, "failed to run yadb screenshot")
	}
	if !strings.Contains(output, "screenshot success") {
		return nil, fmt.Errorf("yadb screenshot failed: %s", output)
	}
	data, err := d.readFileContext(ctx, path)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read yadb screenshot")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.Wrap(err, "failed to decode yadb screenshot")
	}
	return img, nil
}

// getPageXMLByYadb dumps the UI hierarchy using yadb's efficient layout dump.
func (d *AndroidDevice) getPageXMLByYadb() ([]byte, error) {
	return d.getPageXMLByYadbContext(context.Background())
}

func (d *AndroidDevice) getPageXMLByYadbContext(ctx context.Context) ([]byte, error) {
	path := yadbTempPath("layout", "xml")
	defer d.removeRemoteFile(path)
	output, err := d.runYadbContext(ctx, []string{"-layout", path}, 15000)
	if err != nil {
		return nil, errors.Wrap(err, "failed to run yadb layout dump")
	}
	if !strings.Contains(output, "layout dumped to:") {
		return nil, fmt.Errorf("yadb layout dump failed: %s", output)
	}
	data, err := d.readFileContext(ctx, path)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read yadb layout dump")
	}
	return data, nil
}

// inputTextByYadb inputs text by writing it to the device clipboard and
// pasting it, which supports non-ASCII text such as Chinese.
func (d *AndroidDevice) inputTextByYadb(text string) error {
	return d.inputTextByYadbContext(context.Background(), text)
}

func (d *AndroidDevice) inputTextByYadbContext(ctx context.Context, text string) error {
	output, err := d.runYadbAsShellUserContext(ctx, []string{"-keyboard", text}, 5000)
	if err != nil {
		return errors.Wrap(err, "failed to run yadb keyboard")
	}
	if !strings.Contains(output, "Copy text:true") {
		return fmt.Errorf("yadb input text failed: %s", output)
	}
	return nil
}

// clearTextByYadb selects all text in the focused field and deletes it. yadb
// prints nothing on success, so only explicit errors are treated as failures.
func (d *AndroidDevice) clearTextByYadb() error {
	return d.clearTextByYadbContext(context.Background())
}

func (d *AndroidDevice) clearTextByYadbContext(ctx context.Context) error {
	output, err := d.runYadbContext(ctx, []string{"-keyboardClear"}, 5000)
	if err != nil {
		return errors.Wrap(err, "failed to run yadb keyboardClear")
	}
	if strings.Contains(output, "MainException") || strings.Contains(output, "Invalid argument") {
		return fmt.Errorf("yadb keyboardClear failed: %s", output)
	}
	return nil
}
