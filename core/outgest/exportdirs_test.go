package outgest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/logging"
)

func TestRunOutgestFilesEachExportFolder(t *testing.T) {
	dir := t.TempDir()
	processed := filepath.Join(dir, "processed")
	exiftool := filepath.Join(dir, "exiftool")
	if err := os.WriteFile(exiftool, []byte("#!/bin/sh\necho '[{\"DateTimeOriginal\":\"2026:11:04 18:12:17\"}]'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.jpg", "web/b.jpg", "full/c.jpg", "print/d.tif", "edits/e.jpg", "web/f.tif"} {
		path := filepath.Join(processed, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := db.Open(filepath.Join(dir, "catalog.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := db.InitDB(conn); err != nil {
		t.Fatal(err)
	}
	logger, err := logging.New(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()

	p := &Pipeline{DB: conn, Logger: logger, ProcessedPath: processed, ExiftoolPath: exiftool}
	counts, err := p.RunOutgest()
	if err != nil {
		t.Fatal(err)
	}
	if counts.Moved != 4 {
		t.Errorf("moved %d, want 4", counts.Moved)
	}
	for _, name := range []string{"2026/11/a.jpg", "web/2026/11/b.jpg", "full/2026/11/c.jpg", "print/2026/11/d.tif", "edits/e.jpg", "web/f.tif"} {
		if _, err := os.Stat(filepath.Join(processed, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
