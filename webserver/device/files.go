package device

import (
	"context"
	"io"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

type FileType = core.FileType
type DeviceFile = core.DeviceFile
type DeviceFileList = core.DeviceFileList

const (
	FileTypeFile      = core.FileTypeFile
	FileTypeDirectory = core.FileTypeDirectory
)

var (
	ErrPathNotFound = core.ErrPathNotFound
	ErrNotDirectory = core.ErrNotDirectory
	ErrIsDirectory  = core.ErrIsDirectory
)

// FileDevice is implemented by devices exposing the file management API.
type FileDevice interface {
	ListDirectory(ctx context.Context, path string) (*DeviceFileList, error)
	OpenFile(ctx context.Context, path string) (io.ReadCloser, error)
	WriteFile(ctx context.Context, path string, r io.Reader, size int64) error
	DeleteFile(ctx context.Context, path string) error
	CreateDirectory(ctx context.Context, path string) error
}
