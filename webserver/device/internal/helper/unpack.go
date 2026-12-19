package helper

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// Extraction limits: helper archives only contain a single executable and
// a few libraries, so anything larger is a corrupt or hostile zip.
const (
	maxHelperFileSize     = 128 << 20
	maxHelperUnpackedSize = 512 << 20
)

// unpackHelperZip extracts the archive into destDir unless the required
// executable is already there. Entries are unpacked into a temporary sibling
// directory and renamed into place so a crash never leaves a partial helper
// behind.
func unpackHelperZip(data []byte, destDir, required string) error {
	requiredPath := filepath.Join(destDir, required)
	if utils.IsExists(requiredPath) {
		return nil
	}

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("read helper archive: %w", err)
	}
	// Validate names and declared sizes before touching the filesystem.
	type entry struct {
		file *zip.File
		rel  string
	}
	entries := make([]entry, 0, len(zr.File))
	seen := make(map[string]bool, len(zr.File))
	var total uint64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rel, err := archiveEntryRel(f.Name)
		if err != nil {
			return err
		}
		if seen[rel] {
			return fmt.Errorf("duplicate path %q in helper archive", f.Name)
		}
		seen[rel] = true
		if f.UncompressedSize64 > maxHelperFileSize {
			return fmt.Errorf("helper archive entry %s is larger than %d bytes", f.Name, maxHelperFileSize)
		}
		total += f.UncompressedSize64
		if total > maxHelperUnpackedSize {
			return fmt.Errorf("helper archive unpacks to more than %d bytes", maxHelperUnpackedSize)
		}
		entries = append(entries, entry{file: f, rel: rel})
	}

	parent := filepath.Dir(destDir)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return fmt.Errorf("create helper cache parent: %w", err)
	}
	tmpDir, err := os.MkdirTemp(parent, ".helper-")
	if err != nil {
		return fmt.Errorf("create helper temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	for _, e := range entries {
		dst := filepath.Join(tmpDir, e.rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return fmt.Errorf("extract %s: %w", e.rel, err)
		}
		if err := extractZipEntry(e.file, dst); err != nil {
			return fmt.Errorf("extract %s: %w", e.rel, err)
		}
	}

	unpackedExe := filepath.Join(tmpDir, required)
	if !utils.IsExists(unpackedExe) {
		return fmt.Errorf("helper archive is missing %s", required)
	}
	if err := os.Chmod(unpackedExe, 0755); err != nil {
		return fmt.Errorf("chmod %s: %w", required, err)
	}

	if err := os.Rename(tmpDir, destDir); err != nil {
		// Another process may have unpacked the same version first.
		if utils.IsExists(requiredPath) {
			return nil
		}
		if !utils.IsExists(destDir) {
			return fmt.Errorf("install %s: %w", required, err)
		}
		// The directory exists but is incomplete. Move it aside instead of
		// deleting it, so a failed install (locked directory on Windows, wrong
		// permissions) can be rolled back and the old cache survives.
		backup, backupErr := os.MkdirTemp(parent, ".helper-old-")
		if backupErr != nil {
			return fmt.Errorf("install %s: %w", required, err)
		}
		if removeErr := os.Remove(backup); removeErr != nil {
			os.RemoveAll(backup)
			return fmt.Errorf("install %s: %w", required, err)
		}
		if renameErr := os.Rename(destDir, backup); renameErr != nil {
			return fmt.Errorf("install %s: %w", required, err)
		}
		if err := os.Rename(tmpDir, destDir); err != nil {
			if restoreErr := os.Rename(backup, destDir); restoreErr != nil {
				return fmt.Errorf("install %s: %w (previous cache kept at %s)", required, err, backup)
			}
			return fmt.Errorf("install %s: %w", required, err)
		}
		os.RemoveAll(backup)
	}
	return nil
}

// archiveEntryRel returns the slash-relative path an archive entry is unpacked
// to. The hosted archives are flat today, but keeping subdirectories avoids
// silently overwriting files if a helper starts shipping them.
func archiveEntryRel(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("helper archive contains an empty path")
	}
	rel := filepath.Clean(filepath.FromSlash(name))
	if rel == "." || rel == ".." || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" ||
		strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("unsafe path %q in helper archive", name)
	}
	return rel, nil
}

func extractZipEntry(f *zip.File, dst string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	// Trust the bytes actually written, not just the declared sizes.
	written, err := io.Copy(out, io.LimitReader(rc, maxHelperFileSize+1))
	if err != nil {
		out.Close()
		return err
	}
	if written > maxHelperFileSize {
		out.Close()
		os.Remove(dst)
		return fmt.Errorf("entry is larger than %d bytes", maxHelperFileSize)
	}
	return out.Close()
}
