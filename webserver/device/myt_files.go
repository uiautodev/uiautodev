package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"cnb.cool/openmyt/myt-sdk-golang/rpa"
)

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

// FileDevice is implemented by devices exposing the file management API.
type FileDevice interface {
	ListDirectory(ctx context.Context, path string) (*DeviceFileList, error)
	OpenFile(ctx context.Context, path string) (io.ReadCloser, error)
	WriteFile(ctx context.Context, path string, r io.Reader, size int64) error
	DeleteFile(ctx context.Context, path string) error
	CreateDirectory(ctx context.Context, path string) error
}

func mytShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func mytStatPath(ctx context.Context, client rpa.RPA, remotePath string) (FileType, error) {
	q := mytShellQuote(remotePath)
	cmd := "if [ -d " + q + " ]; then echo __MYT_DIR__; elif [ -e " + q + " ] || [ -L " + q + " ]; then echo __MYT_FILE__; else echo __MYT_MISSING__; fi"
	out, code, err := mytExecRPA(ctx, client, cmd)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("stat %s exited with code %d: %s", remotePath, code, strings.TrimSpace(out))
	}
	switch {
	case strings.Contains(out, "__MYT_DIR__"):
		return FileTypeDirectory, nil
	case strings.Contains(out, "__MYT_FILE__"):
		return FileTypeFile, nil
	default:
		return "", ErrPathNotFound
	}
}

func (d *MYTDevice) ListDirectory(ctx context.Context, remotePath string) (*DeviceFileList, error) {
	var result *DeviceFileList
	err := d.withRPA(ctx, func(client rpa.RPA) error {
		kind, err := mytStatPath(ctx, client, remotePath)
		if err != nil {
			return err
		}
		if kind != FileTypeDirectory {
			return ErrNotDirectory
		}
		listPath := remotePath
		if !strings.HasSuffix(listPath, "/") {
			// /sdcard is a symlink; ls/glob needs the trailing slash to traverse it.
			listPath += "/"
		}
		cmd := `dir=` + mytShellQuote(listPath) + `; for f in "$dir"* "$dir".[!.]* "$dir"..?*; do { [ -e "$f" ] || [ -L "$f" ]; } || continue; name=${f##*/}; if [ -d "$f" ]; then t=directory; sz=0; else t=file; sz=$(stat -c %s "$f" 2>/dev/null || echo 0); fi; printf '%s|%s|%s\n' "$t" "$sz" "$name"; done`
		out, code, err := mytExecRPA(ctx, client, cmd)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("list directory %s exited with code %d: %s", remotePath, code, strings.TrimSpace(out))
		}
		files := make([]DeviceFile, 0)
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimRight(line, "\r")
			parts := strings.SplitN(line, "|", 3)
			if line == "" || len(parts) != 3 {
				continue
			}
			fileType := FileType(parts[0])
			if !fileType.Valid() {
				continue
			}
			size, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
			if fileType == FileTypeDirectory {
				size = 0
			}
			name := parts[2]
			if name == "" || name == "." || name == ".." {
				continue
			}
			files = append(files, DeviceFile{Name: name, Path: path.Join(remotePath, name), Type: fileType, Size: size})
		}
		sort.Slice(files, func(i, j int) bool {
			if files[i].Type != files[j].Type {
				return files[i].Type == FileTypeDirectory
			}
			return files[i].Name < files[j].Name
		})
		result = &DeviceFileList{Path: remotePath, Files: files}
		return nil
	})
	return result, err
}

func (d *MYTDevice) OpenFile(ctx context.Context, remotePath string) (io.ReadCloser, error) {
	var kind FileType
	err := d.withRPA(ctx, func(client rpa.RPA) error {
		var err error
		kind, err = mytStatPath(ctx, client, remotePath)
		return err
	})
	if err != nil {
		return nil, err
	}
	if kind == FileTypeDirectory {
		return nil, ErrIsDirectory
	}

	query := url.Values{}
	query.Set("path", remotePath)
	fullURL := d.apiBaseURL() + "/download?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := mytHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download myt file %s: %w", remotePath, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("download myt file %s: HTTP %d: %s", remotePath, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.Body, nil
}

// mytUploadStream streams a multipart/form-data upload to the cloud phone's
// /upload endpoint. When size is known the request carries Content-Length so
// progress and server-side parsing stay reliable; otherwise chunked upload is
// used.
type mytProgressReader struct {
	r     io.Reader
	sent  int64
	total int64
	cb    func(sent, total int64)
}

func (p *mytProgressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.sent += int64(n)
		if p.cb != nil {
			p.cb(p.sent, p.total)
		}
	}
	return n, err
}

func mytUploadStream(ctx context.Context, hostIP string, apiPort int, filename string, src io.Reader, size int64, onProgress func(sent, total int64)) error {
	if apiPort <= 0 {
		return errors.New("myt cloud phone has no API port mapping")
	}
	boundary := fmt.Sprintf("----uiautodev%08x", time.Now().UnixNano())
	escapedName := strings.ReplaceAll(strings.ReplaceAll(filename, `\`, `\\`), `"`, `\"`)
	header := "--" + boundary + "\r\n" +
		"Content-Disposition: form-data; name=\"fileToUpload\"; filename=\"" + escapedName + "\"\r\n" +
		"Content-Type: application/octet-stream\r\n\r\n"
	footer := "\r\n--" + boundary + "--\r\n"
	progress := &mytProgressReader{r: src, total: size, cb: onProgress}
	body := io.MultiReader(strings.NewReader(header), progress, strings.NewReader(footer))

	reqURL := fmt.Sprintf("http://%s:%d/upload", hostIP, apiPort)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	if size >= 0 {
		req.ContentLength = int64(len(header)) + size + int64(len(footer))
	}
	resp, err := mytHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload to myt cloud phone: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upload to myt cloud phone: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	trimmed := strings.TrimSpace(string(respBody))
	if strings.HasPrefix(trimmed, "{") {
		var envelope struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Msg2 string `json:"message"`
		}
		if err := json.Unmarshal([]byte(trimmed), &envelope); err == nil {
			if envelope.Code != 0 && envelope.Code != 200 {
				message := envelope.Msg
				if message == "" {
					message = envelope.Msg2
				}
				return fmt.Errorf("upload to myt cloud phone failed: code=%d msg=%s", envelope.Code, message)
			}
		}
	}
	return nil
}

func (d *MYTDevice) WriteFile(ctx context.Context, remotePath string, r io.Reader, size int64) error {
	if remotePath == "/" {
		return errors.New("cannot overwrite the root directory")
	}
	tempName := fmt.Sprintf("uiautodev-upload-%d", time.Now().UnixNano())
	uploadedPath := "/sdcard/upload/" + tempName
	defer d.removeMYTFiles(uploadedPath)
	if err := mytUploadStream(ctx, d.machine.HostIP, d.machine.APIPort, tempName, r, size, nil); err != nil {
		return err
	}
	targetQ := mytShellQuote(remotePath)
	srcQ := mytShellQuote(uploadedPath)
	command := "if [ -d " + targetQ + " ]; then echo 'target is a directory' >&2; exit 1; fi\n" +
		"mkdir -p -- " + mytShellQuote(path.Dir(remotePath)) + " && mv -f -- " + srcQ + " " + targetQ
	return d.withRPA(ctx, func(client rpa.RPA) error {
		out, code, err := mytExecRPA(ctx, client, command)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("move uploaded file to %s failed: %s", remotePath, strings.TrimSpace(out))
		}
		return nil
	})
}

func (d *MYTDevice) DeleteFile(ctx context.Context, remotePath string) error {
	if remotePath == "/" {
		return errors.New("cannot delete the root directory")
	}
	return d.withRPA(ctx, func(client rpa.RPA) error {
		if _, err := mytStatPath(ctx, client, remotePath); err != nil {
			return err
		}
		out, code, err := mytExecRPA(ctx, client, "rm -rf -- "+mytShellQuote(remotePath))
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("delete %s failed: %s", remotePath, strings.TrimSpace(out))
		}
		return nil
	})
}

func (d *MYTDevice) CreateDirectory(ctx context.Context, remotePath string) error {
	if remotePath == "/" {
		return nil
	}
	out, code, err := d.runRPAShell(ctx, "mkdir -p -- "+mytShellQuote(remotePath))
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("create directory %s failed: %s", remotePath, strings.TrimSpace(out))
	}
	return nil
}
