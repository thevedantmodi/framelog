package upload

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/thevedantmodi/framelog/core/db"
)

type metadata struct {
	hasDate, hasCamera, hasLocation bool
	title                           string
}

// readMetadata reports what the export itself carries. Unlike exif.ReadExif it
// never fills a missing date from the file's time.
func (u *Uploader) readMetadata(path string) (metadata, error) {
	var stderr bytes.Buffer
	cmd := exec.Command(u.ExiftoolPath, "-json", "-n",
		"-DateTimeOriginal", "-CreateDate", "-Model", "-GPSLatitude", "-GPSLongitude", "-XMP-dc:Title", path)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return metadata{}, fmt.Errorf("exiftool: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	var rows []struct {
		DateTimeOriginal string
		CreateDate       string
		Model            string
		GPSLatitude      *float64
		GPSLongitude     *float64
		Title            any // exiftool writes a title like "2026" as a number
	}
	if err := json.Unmarshal(out, &rows); err != nil || len(rows) == 0 {
		return metadata{}, fmt.Errorf("exiftool: unreadable output for %s", filepath.Base(path))
	}
	r := rows[0]
	title := ""
	if r.Title != nil {
		title = fmt.Sprint(r.Title)
	}
	return metadata{
		title:       title,
		hasDate:     r.DateTimeOriginal != "" || r.CreateDate != "",
		hasCamera:   r.Model != "",
		hasLocation: r.GPSLatitude != nil && r.GPSLongitude != nil,
	}, nil
}

// prepareCopy returns the file to send: the export, or a temporary copy with the
// date and camera the export lacks, taken from the catalog. The export is never
// modified. cleanup removes the copy.
func (u *Uploader) prepareCopy(path string) (send string, cleanup func(), err error) {
	none := func() {}
	meta, err := u.readMetadata(path)
	if err != nil {
		return "", none, err
	}
	hash := exportHash(filepath.Base(path))
	if hash == "" || (meta.hasDate && meta.hasCamera) {
		return path, none, nil
	}
	date, camera, err := db.CaptureByHashPrefix(u.DB, hash)
	if err != nil {
		return "", none, err
	}
	var tags []string
	if !meta.hasDate && date != "" {
		tags = append(tags, "-DateTimeOriginal="+date)
	}
	if !meta.hasCamera && camera != "" {
		tags = append(tags, "-Model="+camera)
	}
	if len(tags) == 0 {
		return path, none, nil
	}

	dir, err := os.MkdirTemp("", "framelog-upload-*")
	if err != nil {
		return "", none, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	tmp := filepath.Join(dir, filepath.Base(path))
	if err := copyFile(path, tmp); err != nil {
		cleanup()
		return "", none, err
	}
	args := append([]string{"-overwrite_original"}, tags...)
	if out, err := exec.Command(u.ExiftoolPath, append(args, tmp)...).CombinedOutput(); err != nil {
		cleanup()
		return "", none, fmt.Errorf("exiftool: %w: %s", err, bytes.TrimSpace(out))
	}
	return tmp, cleanup, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
