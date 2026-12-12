package xpi

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// zipTime is the modification time of every entry, so that the same files always give the same package.
var zipTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// WriteZip packages the given files (slash-separated, relative to sourceDir) into a zip file at dest. The
// file is written next to dest and renamed into place, so dest is never left half-written.
func WriteZip(sourceDir string, files []string, dest string) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".web-ext-lite-*.zip")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	zw := zip.NewWriter(tmp)
	for _, name := range files {
		if err = addFile(zw, filepath.Join(sourceDir, filepath.FromSlash(name)), name); err != nil {
			return err
		}
	}
	if err = zw.Close(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func addFile(zw *zip.Writer, src, name string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: zipTime}
	h.SetMode(0o644)
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, f); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	return nil
}

// ContentHash returns a hash of the names and CRC-32 checksums of the entries in a zip file, which identifies
// its contents regardless of compression and timestamps.
func ContentHash(zipPath string) (string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	entries := make([]string, 0, len(r.File))
	for _, f := range r.File {
		entries = append(entries, fmt.Sprintf("%s\x00%08x\x00%d", f.Name, f.CRC32, f.UncompressedSize64))
	}
	sort.Strings(entries)
	h := sha256.New()
	for _, e := range entries {
		_, _ = io.WriteString(h, e+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
