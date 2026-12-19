package myt

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cnb.cool/openmyt/myt-sdk-golang/rpa"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// GetUITree dumps the accessibility hierarchy. The RPA dump endpoint is
// preferred because it does not start a separate uiautomator JVM; when it
// fails, a root shell `uiautomator dump` is used as fallback.
func (d *MYTDevice) GetUITree() (*core.Node, error) {
	xmlContent, rpaErr := d.dumpUITreeRPA()
	if rpaErr == nil {
		if root, err := d.parseMYTUIRoot(xmlContent); err == nil {
			return root, nil
		} else {
			rpaErr = err
		}
	}
	xmlContent, fallbackErr := d.dumpUITreeUIAutomator()
	if fallbackErr != nil {
		if rpaErr != nil {
			return nil, fmt.Errorf("myt UI dump failed: RPA: %v; uiautomator: %w", rpaErr, fallbackErr)
		}
		return nil, fallbackErr
	}
	return d.parseMYTUIRoot(xmlContent)
}

func (d *MYTDevice) dumpUITreeRPA() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var output string
	err := d.withRPA(ctx, func(client rpa.RPA) error {
		var err error
		output, err = client.DumpNodeXml(ctx, false)
		return err
	})
	if err != nil {
		return "", err
	}
	output = strings.TrimSpace(cleanRPCOutput(output))
	if output == "" {
		return "", fmt.Errorf("RPA DumpNodeXml returned empty output")
	}
	return output, nil
}

func (d *MYTDevice) dumpUITreeUIAutomator() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var xmlOut string
	err := d.withRPA(ctx, func(client rpa.RPA) error {
		tmpPath := fmt.Sprintf("/data/local/tmp/uiautodev-window-%d.xml", time.Now().UnixNano())
		out, code, err := mytExecRPA(ctx, client, "uiautomator dump "+mytShellQuote(tmpPath)+" >/dev/null 2>&1")
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("uiautomator dump exited with code %d: %s", code, strings.TrimSpace(out))
		}
		xmlOut, code, err = mytExecRPA(ctx, client, "cat -- "+mytShellQuote(tmpPath)+"; rm -f -- "+mytShellQuote(tmpPath))
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("read uiautomator dump failed with code %d", code)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	xmlOut = strings.TrimSpace(cleanRPCOutput(xmlOut))
	if xmlOut == "" {
		return "", fmt.Errorf("uiautomator dump produced empty output")
	}
	return xmlOut, nil
}

func (d *MYTDevice) parseMYTUIRoot(xmlContent string) (*core.Node, error) {
	root, err := core.ParseUIXML(xmlContent)
	if err != nil {
		return nil, fmt.Errorf("parse myt UI tree: %w", err)
	}
	if root.Rect.Width == 0 || root.Rect.Height == 0 {
		if w, h, sizeErr := d.GetScreenSize(); sizeErr == nil {
			root.Rect.Width = w
			root.Rect.Height = h
		}
	}
	return root, nil
}
