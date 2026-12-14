package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// appPackageDownloadTimeout bounds one package download. Downloads of
// game-sized bundles can legitimately take a while, so it is separate from the
// device install timeout.
var appPackageDownloadTimeout = 30 * time.Minute

// appPackageHTTPClient downloads URL installs. It is a variable so tests can
// substitute a client that trusts their loopback test server.
var appPackageHTTPClient = newAppPackageHTTPClient()

// errAppPackageDownload wraps transport, status and redirect failures so the
// HTTP layer can answer 502 instead of blaming the request.
var errAppPackageDownload = errors.New("app package download failed")

// errAppPackagePrivateAddress rejects package URLs that resolve to a loopback,
// private, link-local or otherwise non-public address. The server performs the
// fetch itself, so without this a caller could use the endpoint to probe the
// host network or cloud metadata services.
var errAppPackagePrivateAddress = errors.New("app package url resolves to a non-public address")

// newAppPackageHTTPClient returns the guarded client used for URL installs. The
// dialer resolves the host and refuses non-public addresses, which also covers
// redirects because every redirect opens a new connection. Proxy environment
// variables are deliberately ignored: they would be another SSRF escape hatch.
func newAppPackageHTTPClient() *http.Client {
	dialer := &net.Dialer{}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("resolve %s: no addresses", host)
			}
			// Reject the whole host when any of its addresses is non-public:
			// picking a public one would still let a DNS answer point the dial
			// at the host's own network.
			for _, ip := range ips {
				if !isPublicIP(ip.IP) {
					return nil, fmt.Errorf("%w: %s", errAppPackagePrivateAddress, ip.IP)
				}
			}
			var lastErr error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
	return &http.Client{Timeout: appPackageDownloadTimeout, Transport: transport}
}

// isPublicIP reports whether ip is a globally routable address. Loopback,
// private, link-local, multicast and unspecified addresses are rejected.
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate()
}

// installAppFromURL queues a package download from the JSON {url} body and
// returns immediately. The task reports download progress and the install
// result; the caller polls it through the task API or the plugin's appTask.
// The download is bounded and guarded against non-public addresses; see
// appInstallHandler's doc comment.
func installAppFromURL(c echo.Context, deviceID string, controller device.AppController) error {
	var req struct {
		URL string `json:"url"`
	}
	decoder := json.NewDecoder(io.LimitReader(c.Request().Body, maxAppPackageFormFieldBytes+1))
	if err := decoder.Decode(&req); err != nil {
		return writeAppError(c, errors.New(`invalid request body: expected {"url": "..."}`))
	}

	source, name, err := parseAppPackageURL(strings.TrimSpace(req.URL), controller.PackageExtension())
	if err != nil {
		return writeAppError(c, err)
	}

	// The task holds a pending slot for the whole download, so a burst of URL
	// installs cannot fill the temporary disk before the queue accepts them.
	task, err := appTasks.enqueue(taskRequest{
		DeviceID:  deviceID,
		Type:      TaskTypeAppInstall,
		FileName:  name,
		RemoteURL: source,
		Temporary: true,
	})
	if err != nil {
		return writeAppError(c, err)
	}
	c.Response().Header().Set("Location", "/api/v1/tasks/"+task.ID)
	return c.JSONPretty(http.StatusAccepted, APIResponse{
		Code:    0,
		Message: "accepted",
		Data:    task,
	}, "  ")
}

// parseAppPackageURL validates a package URL and returns its display name. The
// file is always saved with the platform extension, so a download endpoint does
// not have to expose it in the path (signed and CI artifact URLs often do not).
func parseAppPackageURL(raw, ext string) (string, string, error) {
	if raw == "" {
		return "", "", errors.New("url is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("invalid url: %w", err)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return "", "", fmt.Errorf("unsupported url scheme %q: expected http or https", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", "", errors.New("url must include a host")
	}
	name := path.Base(parsed.Path)
	if name == "" || name == "." || name == "/" {
		name = "download" + ext
	}
	return parsed.String(), name, nil
}

// downloadAppPackage streams a package URL into a temporary file with the
// platform extension. Redirects are followed by the client, and a chunked
// response without a length is still bounded by saveAppPackage. onProgress, if
// set, runs after every read with the downloaded byte count.
func downloadAppPackage(ctx context.Context, client *http.Client, rawURL, ext string, onProgress func(sent, total int64)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errAppPackageDownload, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errAppPackagePrivateAddress) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", errAppPackageDownload, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: HTTP %s", errAppPackageDownload, resp.Status)
	}
	if resp.ContentLength > maxAppPackageBytes {
		return "", errAppPackageTooLarge
	}
	var body io.Reader = resp.Body
	if onProgress != nil {
		body = &packageProgressReader{
			reader:     resp.Body,
			total:      resp.ContentLength,
			onProgress: onProgress,
		}
	}
	localPath, err := saveAppPackage(body, ext)
	if err != nil {
		if errors.Is(err, errAppPackageTooLarge) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", errAppPackageDownload, err)
	}
	return localPath, nil
}

// packageProgressReader reports how many download bytes have been read. The
// total is -1 when the server did not send a Content-Length, in which case the
// caller can only show an indeterminate progress.
type packageProgressReader struct {
	reader     io.Reader
	total      int64
	sent       int64
	onProgress func(sent, total int64)
}

func (r *packageProgressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.sent += int64(n)
		r.onProgress(r.sent, r.total)
	}
	return n, err
}
