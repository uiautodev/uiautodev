package webserver

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// decodeDeviceFilePath converts the URL wildcard path into a clean absolute
// device path. Echo leaves wildcard path parameters percent-encoded, so decode
// them first; a path with no leading slash is relative to the device root.
func decodeDeviceFilePath(c echo.Context) (string, error) {
	raw := c.Param("*")
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return "", fmt.Errorf("invalid path encoding: %w", err)
	}
	if strings.ContainsRune(decoded, 0) {
		return "", errors.New("invalid path")
	}
	if decoded == "" {
		return "/", nil
	}
	if !strings.HasPrefix(decoded, "/") {
		decoded = "/" + decoded
	}
	cleaned := path.Clean(decoded)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned, nil
}

func fileDeviceFor(c echo.Context) (*device.DeviceWrapper, device.FileDevice, error) {
	dev, err := device.NewDevice(c.Param("device_id"))
	if err != nil {
		return nil, nil, err
	}
	fileDev, ok := dev.Device.(device.FileDevice)
	if !ok {
		return dev, nil, errors.New("file management is only supported on MYT devices")
	}
	return dev, fileDev, nil
}

func writeFileError(c echo.Context, err error) error {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, device.ErrPathNotFound):
		status = http.StatusNotFound
	case errors.Is(err, device.ErrNotDirectory), errors.Is(err, device.ErrIsDirectory):
		status = http.StatusBadRequest
	}
	return c.JSONPretty(status, APIResponse{
		Code:    status,
		Message: err.Error(),
	}, "  ")
}

func fileWriteReadOnly(c echo.Context) bool {
	return StreamReadOnly(c.Request().Context())
}

// Lists a device directory or downloads a device file.
//
// Request: none
// Response: APIResponse<device.DeviceFileList>
//
// A directory path returns {path, files}; a file path returns the raw file
// stream instead of JSON.
func deviceFilesGetHandler(c echo.Context) error {
	_, fileDev, err := fileDeviceFor(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	remotePath, err := decodeDeviceFilePath(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	ctx := c.Request().Context()
	list, err := fileDev.ListDirectory(ctx, remotePath)
	if err == nil {
		return c.JSONPretty(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    list,
		}, "  ")
	}
	if !errors.Is(err, device.ErrNotDirectory) {
		return writeFileError(c, err)
	}

	stream, err := fileDev.OpenFile(ctx, remotePath)
	if err != nil {
		return writeFileError(c, err)
	}
	defer stream.Close()

	contentType := "application/octet-stream"
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(remotePath)}); disposition != "" {
		c.Response().Header().Set("Content-Disposition", disposition)
	}
	c.Response().Header().Set("Content-Type", contentType)
	c.Response().WriteHeader(http.StatusOK)
	if _, err := io.Copy(c.Response(), stream); err != nil {
		return err
	}
	return nil
}

// Uploads a file to the device.
//
// Request: raw file bytes in the request body
// Response: APIResponse{code, message}
func deviceFilesPutHandler(c echo.Context) error {
	if fileWriteReadOnly(c) {
		return c.JSONPretty(http.StatusForbidden, APIResponse{
			Code:    403,
			Message: "read-only session cannot modify device files",
		}, "  ")
	}
	_, fileDev, err := fileDeviceFor(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	remotePath, err := decodeDeviceFilePath(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	if remotePath == "/" {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "file path is required"}, "  ")
	}
	if err := fileDev.WriteFile(c.Request().Context(), remotePath, c.Request().Body, c.Request().ContentLength); err != nil {
		return writeFileError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
}

// Deletes a device file or directory.
//
// Request: none
// Response: APIResponse{code, message}
func deviceFilesDeleteHandler(c echo.Context) error {
	if fileWriteReadOnly(c) {
		return c.JSONPretty(http.StatusForbidden, APIResponse{
			Code:    403,
			Message: "read-only session cannot modify device files",
		}, "  ")
	}
	_, fileDev, err := fileDeviceFor(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	remotePath, err := decodeDeviceFilePath(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	if remotePath == "/" {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "path is required"}, "  ")
	}
	if err := fileDev.DeleteFile(c.Request().Context(), remotePath); err != nil {
		return writeFileError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
}

// Creates a device directory.
//
// Request: none
// Response: APIResponse{code, message}
func deviceDirectoriesPutHandler(c echo.Context) error {
	if fileWriteReadOnly(c) {
		return c.JSONPretty(http.StatusForbidden, APIResponse{
			Code:    403,
			Message: "read-only session cannot modify device files",
		}, "  ")
	}
	_, fileDev, err := fileDeviceFor(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	remotePath, err := decodeDeviceFilePath(c)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	if err := fileDev.CreateDirectory(c.Request().Context(), remotePath); err != nil {
		return writeFileError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"path": remotePath},
	}, "  ")
}
