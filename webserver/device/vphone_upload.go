package device

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/pkg/errors"
)

// errVPhoneHostAPIUnavailable marks a host API upload that the server never
// accepted (unreachable, or an old listener without the upload route, or a
// token mismatch), so the caller can fall back to the machine socket push verb.
// Rejected uploads never reach the rename, so they leave no guest file behind.
var errVPhoneHostAPIUnavailable = errors.New("vphone host API is not reachable")

// vphoneHostAPIBase resolves the vphone-vm host HTTP API base URL and token
// for a machine. Explicit VPHONE_API_URL/VPHONE_API_TOKEN overrides win;
// otherwise the managed port registry points at the machine's listener.
func vphoneHostAPIBase(udid string) (string, string, bool) {
	wsURL, token, explicit := vphoneH264Endpoint()
	if explicit {
		if wsURL == "" {
			return "", "", false
		}
		base, err := vphoneHostAPIBaseURL(wsURL)
		if err != nil {
			return "", "", false
		}
		return base, token, true
	}
	machine, err := vphoneMachineName(udid)
	if err != nil {
		return "", "", false
	}
	endpoint, err := vphoneManagedEndpointFor(machine)
	if err != nil {
		return "", "", false
	}
	return fmt.Sprintf("http://127.0.0.1:%d", endpoint.Port), vphoneManagedAPIToken, true
}

// vphoneHostAPIBaseURL turns the host screen WebSocket URL into the HTTP API
// base by swapping the scheme and stripping the screen route.
func vphoneHostAPIBaseURL(wsURL string) (string, error) {
	parsed, err := url.Parse(wsURL)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid vphone host API URL %q", wsURL)
	}
	switch parsed.Scheme {
	case "ws":
		parsed.Scheme = "http"
	case "wss":
		parsed.Scheme = "https"
	default:
		return "", fmt.Errorf("unsupported vphone host API URL scheme %q", parsed.Scheme)
	}
	parsed.Path = strings.TrimSuffix(parsed.Path, "/v1/host/screen")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

type vphoneUploadReader struct {
	reader     io.Reader
	sent       int64
	total      int64
	onProgress func(sent, total int64)
}

func (r *vphoneUploadReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.sent += int64(n)
		if r.onProgress != nil {
			r.onProgress(r.sent, r.total)
		}
	}
	return n, err
}

// vphoneHostAPIUnavailableStatus reports whether an HTTP status means the
// host API did not accept the upload at all: an older vphone-vm lacks the
// route (404/405/501) or the token does not match (401/403). Those installs
// still work over the socket push verb.
func vphoneHostAPIUnavailableStatus(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	default:
		return false
	}
}

// vphoneUploadViaHostAPI streams one host file to a guest path through the
// vphone-vm host HTTP API so byte progress is reported as the request body is
// read. It returns errVPhoneHostAPIUnavailable when the listener is not
// configured, refuses the connection, or rejects the upload with a status
// that means this host does not support it.
func vphoneUploadViaHostAPI(ctx context.Context, udid, localPath, guestPath string, size int64, onProgress func(sent, total int64)) error {
	baseURL, token, ok := vphoneHostAPIBase(udid)
	if !ok {
		return errVPhoneHostAPIUnavailable
	}
	file, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer file.Close()

	uploadURL := baseURL + "/v1/files/content?path=" + url.QueryEscape(guestPath) + "&mode=644"
	body := &vphoneUploadReader{reader: file, total: size, onProgress: onProgress}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() == nil && vphoneDialNotListening(err) {
			return fmt.Errorf("%w: %v", errVPhoneHostAPIUnavailable, err)
		}
		return errors.Wrap(err, "upload IPA via vphone host API")
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("upload IPA via vphone host API: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(reply)))
		if vphoneHostAPIUnavailableStatus(resp.StatusCode) {
			return fmt.Errorf("%w: %v", errVPhoneHostAPIUnavailable, err)
		}
		return err
	}
	return nil
}
