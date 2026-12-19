package ios

import (
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/executil"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// MJPEGHandler proxies the simulator or device MJPEG stream to the client.
func MJPEGHandler(c echo.Context, serial string) error {
	if isSimulatorUDID(serial) {
		return simulatorMJPEGHandler(c, serial)
	}
	port, err := utils.GetFreePort()
	if err != nil {
		return errors.Wrap(err, "failed to get free port")
	}
	iosBin, err := IOSPath()
	if err != nil {
		return errors.Wrap(err, "failed to get ios binary")
	}
	cmd := executil.NewCommand(iosBin, "screenshot", "--udid", serial, "--stream", "--port", strconv.Itoa(port))
	if err := cmd.Start(); err != nil {
		return errors.Wrap(err, "failed to start MJPEG stream command")
	}
	defer func() {
		slog.Debug("kill ios mjpeg server", "port", port)
		cmd.Process.Kill()
	}()
	slog.Info("starting MJPEG stream", "device", "i-"+serial, "port", port)

	// Wait until the server is up
	if err := utils.WaitForPort("127.0.0.1", port, 5*time.Second); err != nil {
		return errors.Wrap(err, "failed to wait for MJPEG server to start")
	}

	// Proxy the MJPEG stream to the client
	mjpegURL := "http://127.0.0.1:" + strconv.Itoa(port)
	proxyResp, err := http.Get(mjpegURL)
	if err != nil {
		return errors.Wrap(err, "failed to connect to MJPEG stream")
	}
	defer proxyResp.Body.Close()

	// Set headers for MJPEG streaming
	c.Response().Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=--BoundaryString")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)

	// Copy the stream to the client
	_, err = io.Copy(c.Response(), proxyResp.Body)
	return err
}

// simulatorMJPEGHandler proxies the devicekit MJPEG stream of a booted
// simulator, which serves the JSON-RPC API and the stream on one port.
func simulatorMJPEGHandler(c echo.Context, udid string) error {
	device := NewIOSDevice(udid)
	if err := device.EnsureWDA(); err != nil {
		return errors.Wrap(err, "ensure simulator runner")
	}
	resp, err := device.devicekit.openStream(c.Request().Context(), "/mjpeg")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	c.Response().Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=--BoundaryString")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)

	_, err = io.Copy(c.Response(), resp.Body)
	return err
}
