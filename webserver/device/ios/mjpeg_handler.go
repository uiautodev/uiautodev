package ios

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net/http"

	"github.com/danielpaulus/go-ios/ios/instruments"
	"github.com/labstack/echo/v4"
	"github.com/pkg/errors"
)

const (
	mjpegBoundary    = "--BoundaryString"
	mjpegFrameHeader = "--BoundaryString\r\nContent-type: image/jpg\r\nContent-Length: %d\r\n\r\n"
	mjpegFrameFooter = "\r\n\r\n"
	mjpegJPEGQuality = 80
)

// MJPEGHandler streams the device MJPEG feed to the client.
func MJPEGHandler(c echo.Context, serial string) error {
	if isSimulatorUDID(serial) {
		return simulatorMJPEGHandler(c, serial)
	}
	// iOS 17.4+ devices need the userspace tunnel for Instruments. Older
	// devices cannot use it and would only wait for the tunnel timeout, so
	// keep the tunnel best-effort and fall back to plain usbmuxd.
	if iosSupportsUserspaceTunnel(physicalIOSVersion(serial)) {
		if err := EnsureIOSUserspaceTunnelForDevice(serial); err != nil {
			slog.Warn("iOS userspace tunnel unavailable for MJPEG stream, falling back to usbmuxd",
				"device", "i-"+serial, "error", err)
		}
	}
	device, err := getDeviceWithRsdProvider(serial)
	if err != nil {
		return errors.Wrap(err, "get iOS device for MJPEG stream")
	}
	shots, err := instruments.NewScreenshotService(device)
	if err != nil {
		return errors.Wrap(err, "start iOS screenshots for MJPEG stream")
	}
	defer shots.Close()

	slog.Info("starting MJPEG stream", "device", "i-"+serial)
	c.Response().Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+mjpegBoundary)
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)
	c.Response().Flush()

	return streamMJPEG(c.Request().Context(), c.Response(), shots.TakeScreenshot, c.Response().Flush)
}

// streamMJPEG writes screenshots as multipart JPEG frames until the request is
// canceled or a capture fails.
func streamMJPEG(ctx context.Context, w io.Writer, capture func() ([]byte, error), flush func()) error {
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		pngBytes, err := capture()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return errors.Wrap(err, "capture MJPEG frame")
		}
		frame, err := encodeMJPEGFrame(pngBytes)
		if err != nil {
			return err
		}
		if _, err := w.Write(frame); err != nil {
			return err
		}
		if flush != nil {
			flush()
		}
	}
}

// encodeMJPEGFrame converts one PNG screenshot into a multipart MJPEG frame.
func encodeMJPEGFrame(pngBytes []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, errors.Wrap(err, "decode MJPEG frame")
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: mjpegJPEGQuality}); err != nil {
		return nil, errors.Wrap(err, "encode MJPEG frame")
	}
	var frame bytes.Buffer
	_, _ = fmt.Fprintf(&frame, mjpegFrameHeader, jpg.Len())
	frame.Write(jpg.Bytes())
	frame.WriteString(mjpegFrameFooter)
	return frame.Bytes(), nil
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
