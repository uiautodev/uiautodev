package core

import "errors"

// FileType distinguishes entries returned by the device file API.
type FileType string

const (
	FileTypeFile      FileType = "file"
	FileTypeDirectory FileType = "directory"
)

func (t FileType) Valid() bool {
	return t == FileTypeFile || t == FileTypeDirectory
}

// DeviceFile is one entry in a device directory listing.
type DeviceFile struct {
	Name string   `json:"name" example:"photo.jpg"`
	Path string   `json:"path" example:"/sdcard/photo.jpg"`
	Type FileType `json:"type" example:"file"`
	Size int64    `json:"size" example:"2048"`
}

// DeviceFileList is the directory listing payload returned by the files API.
type DeviceFileList struct {
	Path  string       `json:"path" example:"/sdcard"`
	Files []DeviceFile `json:"files"`
}

var (
	// ErrPathNotFound reports a missing device file or directory.
	ErrPathNotFound = errors.New("file or directory not found")
	// ErrNotDirectory reports a listing request aimed at a regular file.
	ErrNotDirectory = errors.New("path is not a directory")
	// ErrIsDirectory reports a file operation aimed at a directory.
	ErrIsDirectory = errors.New("path is a directory")
)
