package sim

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/cardverify"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/hasher"
)

// scenario is one story from a shoot. Scenarios run in order and build on
// each other: the card and library carry over from one to the next.
type scenario struct {
	id, title, story string
	// needsFakeRclone marks scenarios that make rclone fail on purpose.
	needsFakeRclone bool
	run             func(s *sim, c *check) error
}

// check collects failed expectations and narration for one scenario.
type check struct {
	failures, notes []string
}

func (c *check) expect(ok bool, format string, args ...any) {
	if !ok {
		c.failures = append(c.failures, fmt.Sprintf(format, args...))
	}
}

func (c *check) note(format string, args ...any) {
	c.notes = append(c.notes, fmt.Sprintf(format, args...))
}

func (s *sim) runScenario(n int, sc scenario) Result {
	r := Result{ID: sc.id, Title: sc.title}
	s.say("▶ %d. %s  [%s]\n   %s\n", n, sc.title, sc.id, sc.story)
	if sc.needsFakeRclone && s.tools.realRclone {
		r.Skipped = true
		s.say("   – skipped: needs the fake rclone to simulate a full drive\n\n")
		return r
	}
	start := time.Now()
	c := &check{}
	if err := sc.run(s, c); err != nil {
		c.failures = append(c.failures, err.Error())
	}
	r.Duration = time.Since(start)
	r.Notes, r.Failures = c.notes, c.failures
	r.Passed = len(c.failures) == 0
	for _, note := range c.notes {
		s.say("   · %s\n", note)
	}
	for _, f := range c.failures {
		s.say("   ✗ %s\n", f)
	}
	if r.Passed {
		s.say("   ✓ passed (%s)\n\n", r.Duration.Round(10*time.Millisecond))
	} else {
		s.say("   FAILED\n\n")
	}
	return r
}

// ---- narration helpers --------------------------------------------------------

func describePreview(c *check, p *cardverify.Preview) {
	if p == nil {
		c.note("preview: none")
		return
	}
	line := fmt.Sprintf("preview: %d new, %d already imported", len(p.New), p.InLibrary)
	if p.Ignored > 0 {
		line += fmt.Sprintf(", %d skipped by File Types", p.Ignored)
	}
	c.note("%s", line)
}

func describeReport(c *check, r db.CardReport) {
	verdict := "DO NOT FORMAT"
	if r.SafeToFormat {
		verdict = "SAFE TO FORMAT"
	}
	c.note("verdict: %s — %d/%d verified, backup %s", verdict, r.FilesVerified, r.FilesTotal, r.BackupState)
	for _, p := range r.Problems {
		c.note("  problem: %s", p)
	}
}

// verifyViaSocket runs the panel's "Check inserted card" and returns the card.
func (s *sim) verifyViaSocket(c *check) (map[string]any, error) {
	// The card run that just reported may still be releasing the card for
	// a moment; the menu shows "already being checked" in that case, and a
	// person would simply press again.
	var m map[string]any
	var err error
	for i := 0; i < 50; i++ {
		if m, err = s.command("verify_card"); err != nil {
			return nil, err
		}
		if m["error"] != "card_busy" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.drainReports() // Check inserted card saves a report too; don't let insert() mistake it for the next run's
	card, ok := m["card"].(map[string]any)
	if m["ok"] != true || !ok {
		return nil, fmt.Errorf("verify_card failed: %v", m)
	}
	safe := card["safe_to_format"] == true
	c.note("Check inserted card → safe to format: %v", safe)
	return card, nil
}

func problemsOf(card map[string]any) string {
	var out []string
	for _, p := range card["problems"].([]any) {
		out = append(out, fmt.Sprint(p))
	}
	return strings.Join(out, " | ")
}

// ---- the scenarios ------------------------------------------------------------

var scenarios = []scenario{
	{
		id:    "fresh-card",
		title: "First import of a fresh card",
		story: "A card with 2 RAW+JPEG pairs, 2 HEIF stills and 2 XAVC clips goes in.",
		run: func(s *sim, c *check) error {
			p, r, err := s.insert()
			if err != nil {
				return err
			}
			describePreview(c, p)
			describeReport(c, r)
			c.expect(p != nil && len(p.New) == 8 && p.InLibrary == 0, "preview should find 8 new files")
			c.expect(r.SafeToFormat, "card should be safe to format")
			c.expect(r.FilesTotal == 8 && r.FilesVerified == 8, "want 8/8 verified, got %d/%d", r.FilesVerified, r.FilesTotal)
			c.expect(r.FilesNew == 8, "want 8 newly imported, got %d", r.FilesNew)
			c.expect(r.BackupState == cardverify.BackupVerified, "backup state = %q", r.BackupState)
			c.expect(r.CameraModels == "ILCE-7CM2", "camera = %q", r.CameraModels)
			if _, err := os.Stat(r.ReportPath); err != nil {
				c.expect(false, "receipt missing: %v", err)
			} else {
				c.note("receipt: %s", filepath.Base(r.ReportPath))
			}

			// What the menu bar would show right now.
			st, err := s.command("status")
			if err != nil {
				return err
			}
			c.expect(st["photo_count"] == float64(8), "status photo_count = %v", st["photo_count"])
			lc, _ := st["last_card"].(map[string]any)
			c.expect(lc != nil && lc["safe_to_format"] == true, "status last_card = %v", st["last_card"])
			cp, _ := st["card_preview"].(map[string]any)
			c.expect(cp != nil && cp["files_new"] == float64(8), "status card_preview = %v", st["card_preview"])
			c.note("menu bar status: %v photos, last card safe = %v", st["photo_count"], lc["safe_to_format"])
			return nil
		},
	},
	{
		id:    "same-card-again",
		title: "Re-inserting a card that's already imported",
		story: "You eject the card and put it back in. Nothing should be copied again.",
		run: func(s *sim, c *check) error {
			// Copies written in the same second a check starts can't be proven
			// untouched since it and are re-hashed once; let a second pass.
			time.Sleep(1100 * time.Millisecond)
			if err := s.eject(); err != nil {
				return err
			}
			p, r, err := s.insert()
			if err != nil {
				return err
			}
			describePreview(c, p)
			describeReport(c, r)
			c.expect(p != nil && len(p.New) == 0 && p.InLibrary == 8, "preview should find nothing new")
			c.expect(s.duplicatesParked() == 0, "files were copied again (%d parked as duplicates)", s.duplicatesParked())
			c.expect(r.SafeToFormat, "card should still be safe to format")
			c.expect(r.FilesExisting == 8 && r.FilesNew == 0, "want 0 new / 8 existing, got %d / %d", r.FilesNew, r.FilesExisting)
			// Verify reuses the first check for the card side. The library and
			// backup copies may have been written in the same second the first
			// check began; if so they are re-hashed this once.
			read := s.lastReadSummary()
			c.note("verify: %s", read)
			c.expect(strings.Contains(read, "8 files unchanged"), "want card side reused, got %q", read)

			// The next time, nothing at all is re-read.
			if err := s.eject(); err != nil {
				return err
			}
			if _, _, err := s.insert(); err != nil {
				return err
			}
			read = s.lastReadSummary()
			c.note("verify again: %s", read)
			c.expect(strings.HasPrefix(read, "read 0 B of ") && strings.Contains(read, "8 files unchanged"),
				"second re-insert should re-read nothing, got %q", read)

			// Recent Cards: every check so far, newest first, and the newest
			// says how many files it confirmed without re-reading.
			h, err := s.command("card_history")
			if err != nil {
				return err
			}
			cards, _ := h["cards"].([]any)
			c.expect(h["ok"] == true && len(cards) == 3, "card_history = %d cards, want 3", len(cards))
			if len(cards) > 0 {
				newest, _ := cards[0].(map[string]any)
				c.expect(newest["files_reused"] == float64(8), "newest files_reused = %v, want 8", newest["files_reused"])
				c.note("menu Recent Cards: %d checks, newest reused %v files", len(cards), newest["files_reused"])

				// The receipt inside the panel: every file, and both tallies.
				full, err := s.call(fmt.Sprintf(`{"command":"card_report","id":%v}`, newest["id"]))
				if err != nil {
					return err
				}
				files, _ := full["files"].([]any)
				c.expect(len(files) == 8 && full["library_verified"] == float64(8) && full["backup_verified"] == float64(8),
					"card_report = %d files, library %v, backup %v, want 8 each",
					len(files), full["library_verified"], full["backup_verified"])
			}
			return nil
		},
	},
	{
		id:    "more-shots",
		title: "Shooting more on the same card",
		story: "You shoot one more RAW and one more clip, then insert the card again.",
		run: func(s *sim, c *check) error {
			if err := s.eject(); err != nil {
				return err
			}
			if err := s.shoot("ARW"); err != nil {
				return err
			}
			if err := s.film(); err != nil {
				return err
			}
			p, r, err := s.insert()
			if err != nil {
				return err
			}
			describePreview(c, p)
			describeReport(c, r)
			c.expect(p != nil && len(p.New) == 2, "preview should find exactly the 2 new files")
			c.expect(r.SafeToFormat && r.FilesTotal == 10, "want safe with 10 files, got safe=%v total=%d", r.SafeToFormat, r.FilesTotal)
			c.expect(r.FilesNew == 2, "want 2 newly imported, got %d", r.FilesNew)
			// Only the 2 new files are read in full; the 8 from before are reused.
			read := s.lastReadSummary()
			c.note("verify: %s", read)
			c.expect(strings.Contains(read, "8 files unchanged") && !strings.HasPrefix(read, "read 0 B"),
				"want only the 2 new files read, got %q", read)
			return nil
		},
	},
	{
		id:    "backup-unplugged",
		title: "Backup drive not plugged in",
		story: "You insert the card with the backup drive unplugged, then plug it in and press Check inserted card.",
		run: func(s *sim, c *check) error {
			if err := s.eject(); err != nil {
				return err
			}
			if err := os.Rename(s.backupDir, s.backupUnplugged); err != nil {
				return err
			}
			_, r, err := s.insert()
			if err != nil {
				return err
			}
			describeReport(c, r)
			c.expect(!r.SafeToFormat, "must NOT be safe to format with the backup drive missing")
			c.expect(r.BackupState == cardverify.BackupDriveMissing, "backup state = %q", r.BackupState)
			c.expect(strings.Contains(problemsText(r), "not connected"), "problem should say the drive isn't connected")

			if err := os.Rename(s.backupUnplugged, s.backupDir); err != nil {
				return err
			}
			c.note("backup drive plugged back in")
			card, err := s.verifyViaSocket(c)
			if err != nil {
				return err
			}
			c.expect(card["safe_to_format"] == true, "should be safe once the drive is back: %s", problemsOf(card))
			return nil
		},
	},
	{
		id:              "backup-full",
		title:           "Backup drive is full",
		story:           "The backup drive fills up during a card import. Then you free space and press Retry Backup.",
		needsFakeRclone: true,
		run: func(s *sim, c *check) error {
			if err := s.eject(); err != nil {
				return err
			}
			if err := os.WriteFile(s.fullMarker, nil, 0o644); err != nil {
				return err
			}
			if err := s.shoot("ARW"); err != nil {
				return err
			}
			_, r, err := s.insert()
			if err != nil {
				return err
			}
			describeReport(c, r)
			c.expect(!r.SafeToFormat, "must NOT be safe to format when the backup failed")
			c.expect(r.BackupState == cardverify.BackupIncomplete, "backup state = %q", r.BackupState)

			st, err := s.command("status")
			if err != nil {
				return err
			}
			b, _ := st["backup"].(map[string]any)
			c.expect(b != nil && b["last_outcome"] == "failed", "status backup = %v", st["backup"])
			c.expect(b != nil && b["last_error"] == "Backup drive is full", "backup error = %v", b["last_error"])
			c.expect(b != nil && b["pending"] == true, "backup should be pending")
			if b != nil {
				c.note("menu bar shows: ⚠ Backup failed: %v", b["last_error"])
			}

			os.Remove(s.fullMarker)
			c.note("space freed")
			m, err := s.command("backup_now")
			if err != nil {
				return err
			}
			c.expect(m["ok"] == true && m["outcome"] == "ok", "Retry Backup = %v", m)
			c.note("Retry Backup → %v", m["outcome"])
			card, err := s.verifyViaSocket(c)
			if err != nil {
				return err
			}
			c.expect(card["safe_to_format"] == true, "should be safe after the retry: %s", problemsOf(card))
			return nil
		},
	},
	{
		id:    "corrupt-library-copy",
		title: "A library copy gets corrupted",
		story: "One byte in the middle of an imported RAW changes on disk. Check inserted card must notice.",
		run: func(s *sim, c *check) error {
			lib, err := s.libraryFile(".arw")
			if err != nil {
				return err
			}
			orig, err := os.ReadFile(lib)
			if err != nil {
				return err
			}
			bad := append([]byte(nil), orig...)
			bad[len(bad)/2] ^= 0xFF // same size, middle byte — a quick hash can't see this
			if err := os.WriteFile(lib, bad, 0o644); err != nil {
				return err
			}
			c.note("flipped one byte in %s", filepath.Base(lib))
			card, err := s.verifyViaSocket(c)
			if err != nil {
				return err
			}
			c.expect(card["safe_to_format"] == false, "a corrupt library copy must block formatting")
			c.expect(strings.Contains(problemsOf(card), "byte-for-byte"), "problem should name the mismatch: %s", problemsOf(card))
			c.expect(strings.HasPrefix(s.lastReadSummary(), "full check:"),
				"Check inserted card must re-read everything, got %q", s.lastReadSummary())
			c.note("problem: %s", problemsOf(card))

			if err := os.WriteFile(lib, orig, 0o644); err != nil {
				return err
			}
			c.note("library file restored")
			card, err = s.verifyViaSocket(c)
			if err != nil {
				return err
			}
			c.expect(card["safe_to_format"] == true, "should be safe once restored: %s", problemsOf(card))
			return nil
		},
	},
	{
		id:    "unknown-file-type",
		title: "A file type Framelog doesn't know",
		story: "Something Framelog can't import appears in DCIM/. Formatting would destroy it.",
		run: func(s *sim, c *check) error {
			odd := filepath.Join(s.cardDir(), "DCIM/100MSDCF/DSC09999.XYZ")
			if err := s.write(odd, 1_000); err != nil {
				return err
			}
			card, err := s.verifyViaSocket(c)
			if err != nil {
				return err
			}
			c.expect(card["safe_to_format"] == false, "an unknown file must block formatting")
			c.expect(strings.Contains(problemsOf(card), "DSC09999.XYZ"), "problem should name the file: %s", problemsOf(card))
			c.note("problem: %s", problemsOf(card))
			if err := os.Remove(odd); err != nil {
				return err
			}
			card, err = s.verifyViaSocket(c)
			if err != nil {
				return err
			}
			c.expect(card["safe_to_format"] == true, "should be safe once removed: %s", problemsOf(card))
			return nil
		},
	},
	{
		id:    "jpeg-switched-off",
		title: "Switching JPEG off in File Types",
		story: "You only keep RAW, so you switch JPEG off and shoot another RAW+JPEG pair. Then you switch it back on.",
		run: func(s *sim, c *check) error {
			var types []string
			for _, ext := range []string{".arw", ".hif", ".cr3", ".cr2", ".nef", ".raf", ".orf", ".rw2",
				".dng", ".heic", ".mp4", ".mov", ".wav"} {
				types = append(types, fmt.Sprintf("%q", ext))
			}
			m, err := s.call(`{"command":"set_import_types","types":[` + strings.Join(types, ",") + `]}`)
			if err != nil {
				return err
			}
			c.expect(m["ok"] == true, "set_import_types = %v", m)
			c.note("File Types: JPEG switched off")

			if err := s.eject(); err != nil {
				return err
			}
			if err := s.shoot("ARW", "JPG"); err != nil {
				return err
			}
			p, r, err := s.insert()
			if err != nil {
				return err
			}
			describePreview(c, p)
			describeReport(c, r)
			c.expect(p != nil && len(p.New) == 1 && p.Ignored == 3, "preview should find 1 new RAW and skip 3 JPEGs")
			c.expect(r.SafeToFormat, "skipped JPEGs must not block — you chose to drop them")
			c.expect(r.FilesIgnored == 3, "want 3 ignored, got %d", r.FilesIgnored)

			if _, err := s.call(`{"command":"set_import_types","types":null}`); err != nil {
				return err
			}
			c.note("File Types: reset to defaults, card re-inserted")
			if err := s.eject(); err != nil {
				return err
			}
			p, r, err = s.insert()
			if err != nil {
				return err
			}
			describePreview(c, p)
			describeReport(c, r)
			c.expect(p != nil && len(p.New) == 1, "the never-imported JPEG should now be new")
			c.expect(r.SafeToFormat && r.FilesIgnored == 0, "want safe with nothing ignored")
			return nil
		},
	},
	{
		id:    "wrong-quick-match",
		title: "The quick check guesses wrong",
		story: "A new photo's quick fingerprint happens to match a different library photo. The full check must catch it and import it anyway.",
		run: func(s *sim, c *check) error {
			if err := s.eject(); err != nil {
				return err
			}
			if err := s.shoot("ARW"); err != nil {
				return err
			}
			newest := filepath.Join(s.cardDir(), fmt.Sprintf("DCIM/100MSDCF/DSC%05d.ARW", s.nextShot-1))
			qh, err := hasher.QuickHash(newest)
			if err != nil {
				return err
			}
			decoy := db.Photo{Hash: "decoy-not-this-photo", ImportedPath: "/nowhere/decoy.arw", QuickHash: qh}
			if err := db.InsertPhoto(s.conn, decoy); err != nil {
				return err
			}
			defer s.conn.Exec("DELETE FROM photos WHERE hash = ?", decoy.Hash) //nolint:errcheck

			p, r, err := s.insert()
			if err != nil {
				return err
			}
			describePreview(c, p)
			describeReport(c, r)
			c.expect(p != nil && len(p.New) == 0, "setup: the preview should have been fooled")
			c.expect(r.SafeToFormat, "the full check should catch the miss, import the photo, and end safe")
			var n int
			s.conn.QueryRow("SELECT COUNT(*) FROM photos WHERE original_filename = ?", filepath.Base(newest)).Scan(&n) //nolint:errcheck
			c.expect(n == 1, "the photo should be in the library (rows = %d)", n)
			return nil
		},
	},
	{
		id:    "app-edits-library-file",
		title: "Another app rewrites a library photo",
		story: "An editor saves metadata into an imported JPG, changing its bytes. The backup must keep the camera original and say so, not overwrite it.",
		run: func(s *sim, c *check) error {
			lib, err := s.libraryFile(".jpg")
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(s.originals, lib)
			if err != nil {
				return err
			}
			bak := filepath.Join(backup.DestDir(s.getBackupPath()), rel)
			orig, err := os.ReadFile(lib)
			if err != nil {
				return err
			}
			if err := os.WriteFile(lib, append(append([]byte(nil), orig...), []byte("app-metadata")...), 0o644); err != nil {
				return err
			}
			c.note("rewrote %s in the library", filepath.Base(lib))

			m, err := s.command("backup_now")
			if err != nil {
				return err
			}
			c.expect(m["ok"] == true && m["outcome"] == "ok", "Retry Backup = %v (kept originals is not a failure)", m)
			c.expect(m["files_kept"] == float64(1), "files_kept = %v, want 1", m["files_kept"])
			got, _ := os.ReadFile(bak)
			c.expect(string(got) == string(orig), "the backup copy was overwritten — the camera original is gone")

			st, err := s.command("status")
			if err != nil {
				return err
			}
			b, _ := st["backup"].(map[string]any)
			c.expect(b != nil && b["files_kept"] == float64(1) && b["pending"] == false,
				"status backup = %v, want files_kept 1 and not pending", st["backup"])
			c.note("menu bar shows: ⚠ 1 library file was changed by another app — the backup kept the original")

			card, err := s.verifyViaSocket(c)
			if err != nil {
				return err
			}
			c.expect(card["safe_to_format"] == false && strings.Contains(problemsOf(card), "library cop"),
				"the edited library copy must block formatting: %s", problemsOf(card))

			if err := os.WriteFile(lib, orig, 0o644); err != nil {
				return err
			}
			c.note("library file restored")
			if m, err = s.command("backup_now"); err != nil {
				return err
			}
			c.expect(m["outcome"] == "ok" && m["files_kept"] == float64(0), "after restoring: %v", m)
			return nil
		},
	},
	{
		id:              "interrupted-import",
		title:           "The card is pulled out mid-copy",
		story:           "The card comes out half-way through the second of three new photos, and a cut-off copy of the third is lying in inbox/. Then the card goes back in.",
		needsFakeRclone: true,
		run: func(s *sim, c *check) error {
			if err := s.eject(); err != nil {
				return err
			}
			before, err := db.PhotoCount(s.conn)
			if err != nil {
				return err
			}
			first := s.nextShot
			for i := 0; i < 3; i++ {
				if err := s.shoot("ARW"); err != nil {
					return err
				}
			}
			if err := os.WriteFile(s.pullMarker, nil, 0o644); err != nil {
				return err
			}
			_, r, err := s.insert()
			if err != nil {
				return err
			}
			describeReport(c, r)
			c.expect(!r.SafeToFormat, "a card that was pulled out must NOT be safe to format")
			c.expect(strings.Contains(problemsText(r), "removed"), "problem should say the card was removed: %s", problemsText(r))
			n, _ := db.PhotoCount(s.conn)
			c.expect(n == before+1, "only the photo copied in full should be imported, got %d", n-before)

			// What a killed copy or a power cut can leave behind.
			third := fmt.Sprintf("100MSDCF/DSC%05d.ARW", first+2)
			whole, err := os.ReadFile(filepath.Join(s.cardPath(), "DCIM", third))
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(s.inbox, third), whole[:len(whole)/2], 0o644); err != nil {
				return err
			}
			time.Sleep(500 * time.Millisecond) // let the watcher notice the card is gone
			c.note("card put back in, with half of %s in inbox/", filepath.Base(third))
			p, r, err := s.insert()
			if err != nil {
				return err
			}
			describePreview(c, p)
			describeReport(c, r)
			c.expect(p != nil && len(p.New) == 2, "preview should find the 2 photos still missing")
			c.expect(r.SafeToFormat, "should be safe once every photo is really there: %s", problemsText(r))
			n, _ = db.PhotoCount(s.conn)
			c.expect(n == before+3, "want exactly 3 more photos in the catalog, got %d", n-before)
			c.expect(s.inboxLeftovers() == 0, "%d file(s) left in inbox/", s.inboxLeftovers())
			return nil
		},
	},
	{
		id:    "catalog-snapshot",
		title: "The catalog is backed up too",
		story: "Every backup also saves a dated snapshot of the catalog. Then the snapshot folder is blocked: photos and the card verdict must not suffer.",
		run: func(s *sim, c *check) error {
			if err := s.eject(); err != nil {
				return err
			}
			if err := s.shoot("ARW"); err != nil {
				return err
			}
			if _, _, err := s.insert(); err != nil {
				return err
			}
			// The card check after the import added a report; save that too.
			if _, err := s.command("backup_now"); err != nil {
				return err
			}
			snaps, err := s.catalogSnapshots()
			if err != nil {
				return err
			}
			c.expect(len(snaps) > 1 && len(snaps) <= backup.MaxCatalogSnapshots, "%d snapshots on the drive", len(snaps))
			if len(snaps) == 0 {
				return nil
			}
			newest := snaps[len(snaps)-1]
			c.expect(db.CheckIntegrity(newest) == nil, "newest snapshot is damaged")
			live, err := db.PhotoCount(s.conn)
			if err != nil {
				return err
			}
			saved, err := db.SnapshotPhotoCount(newest)
			c.expect(err == nil && saved == live, "snapshot lists %d photos (%v), the catalog %d", saved, err, live)
			c.note("%d snapshots; newest %s lists all %d photos", len(snaps), filepath.Base(newest), saved)

			if _, err := s.command("backup_now"); err != nil {
				return err
			}
			again, err := s.catalogSnapshots()
			if err != nil {
				return err
			}
			c.expect(len(again) == len(snaps) && again[len(again)-1] == newest, "an unchanged catalog was saved again")
			c.note("nothing changed → no new snapshot")

			// A plain file where the folder belongs: every snapshot fails.
			dir := backup.CatalogDir(s.getBackupPath())
			if err := os.Rename(dir, dir+"-aside"); err != nil {
				return err
			}
			if err := os.WriteFile(dir, nil, 0o644); err != nil {
				return err
			}
			if err := s.eject(); err != nil {
				return err
			}
			if err := s.shoot("ARW"); err != nil {
				return err
			}
			_, r, err := s.insert()
			if err != nil {
				return err
			}
			describeReport(c, r)
			c.expect(r.SafeToFormat && r.FilesNew == 1, "a failed snapshot must not change the card verdict")
			st, err := s.command("status")
			if err != nil {
				return err
			}
			b, _ := st["backup"].(map[string]any)
			c.expect(b != nil && b["last_outcome"] == "ok" && b["pending"] == false,
				"a failed snapshot must not make the photo backup look failed: %v", st["backup"])
			log, err := os.ReadFile(filepath.Join(s.photos, "framelog.log"))
			if err != nil {
				return err
			}
			c.expect(strings.Contains(string(log), "catalog snapshot failed"), "the failure should be in the log")
			c.expect(b["catalog_error"] != "", "status should carry the catalog warning")
			c.note("snapshot folder blocked → photo backup still ok, card still safe; menu bar warns: %v", b["catalog_error"])

			if err := os.Remove(dir); err != nil {
				return err
			}
			if err := os.Rename(dir+"-aside", dir); err != nil {
				return err
			}
			if _, err := s.command("backup_now"); err != nil {
				return err
			}
			if st, err = s.command("status"); err != nil {
				return err
			}
			b, _ = st["backup"].(map[string]any)
			c.expect(b != nil && b["catalog_error"] == "", "the warning should be gone: %v", st["backup"])
			after, err := s.catalogSnapshots()
			if err != nil {
				return err
			}
			c.expect(len(after) > 0 && after[len(after)-1] != newest, "the next backup should save a snapshot again")
			c.note("folder unblocked → next backup saved a new snapshot")
			return nil
		},
	},
	{
		id:    "remove-photos",
		title: "Removing photos from the library",
		story: "Old photos go to the Trash from the Mac and the backup drive; the card can still bring them back.",
		run: func(s *sim, c *check) error {
			raw, err := s.libraryFile("arw")
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(s.originals, raw)
			if err != nil {
				return err
			}
			copyPath := filepath.Join(backup.DestDir(s.getBackupPath()), rel)
			before, err := db.PhotoCount(s.conn)
			if err != nil {
				return err
			}
			// The last run's report arrives just before the watcher goes idle.
			ask := func(rest string) (m map[string]any, err error) {
				for i := 0; i < 50; i++ {
					m, err = s.call(fmt.Sprintf(`{"command":"remove_photos","paths":[%q],%s}`, raw, rest))
					if err != nil || m["error"] != "ingest_already_running" {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				return m, err
			}
			m, err := ask(`"dry_run":true`)
			if err != nil {
				return err
			}
			c.expect(m["photos"] == 1.0 && m["on_backup"] == 1.0 && m["file_types"] == "ARW 1", "dry run: %v", m)
			if _, err := os.Stat(raw); err != nil {
				return fmt.Errorf("the dry run touched the photo: %w", err)
			}
			if m, err = ask(`"from_backup":true,"expected":1`); err != nil {
				return err
			}
			c.expect(m["removed"] == 1.0 && m["failed"] == 0.0, "removal: %v", m)
			for _, p := range []string{raw, copyPath} {
				_, err := os.Stat(p)
				c.expect(os.IsNotExist(err), "%s is still there", p)
			}
			after, err := db.PhotoCount(s.conn)
			if err != nil {
				return err
			}
			c.expect(after == before-1, "catalog went from %d to %d photos", before, after)
			c.note("1 RAW moved to the Trash on both drives; the catalog lists %d photos, was %d", after, before)

			// The card still holds it: that is an ordinary new photo again.
			if err := s.eject(); err != nil {
				return err
			}
			_, r, err := s.insert()
			if err != nil {
				return err
			}
			describeReport(c, r)
			_, statErr := os.Stat(raw)
			c.expect(r.SafeToFormat && statErr == nil, "the card should bring the photo back: %v", problemsText(r))
			return nil
		},
	},
	{
		id:    "eject-card",
		title: "Ejecting the card from the panel",
		story: "The ring is green, so you click Eject and pull the card out.",
		run: func(s *sim, c *check) error {
			eject := func(volume string) (m map[string]any, err error) {
				for i := 0; i < 50; i++ { // the last run may still be letting go of the card
					m, err = s.call(fmt.Sprintf(`{"command":"eject_card","volume":%q}`, volume))
					if err != nil || m["error"] != "card_busy" {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				return m, err
			}
			m, err := eject("../BackupDrive")
			if err != nil {
				return err
			}
			c.expect(m["error"] == "no_card", "only a card may be ejected: %v", m)
			if m, err = eject(cardName); err != nil {
				return err
			}
			c.expect(m["ok"] == true, "eject: %v", m)
			_, statErr := os.Stat(s.mountedPath())
			c.expect(os.IsNotExist(statErr), "the card is still mounted")
			st, err := s.command("status")
			if err != nil {
				return err
			}
			c.expect(st["card_preview"] == nil, "status still shows the card")
			if m, err = eject(cardName); err != nil {
				return err
			}
			c.expect(m["error"] == "no_card", "nothing left to eject: %v", m)
			c.note("card ejected; status no longer lists it")
			return nil
		},
	},
	{
		id:    "library-check",
		title: "A photo goes bad on each drive",
		story: "Months later one library file and one backup copy have silently changed. The check finds both and repairs them.",
		run: func(s *sim, c *check) error {
			lib, err := s.libraryFile("arw")
			if err != nil {
				return err
			}
			other, err := s.libraryFile("hif")
			if err != nil {
				return err
			}
			edited, err := s.libraryFile("mp4")
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(s.originals, other)
			bak := filepath.Join(backup.DestDir(s.getBackupPath()), rel)
			want := map[string]string{}
			for _, p := range []string{lib, bak} {
				if want[p], err = hasher.HashFile(p); err != nil {
					return err
				}
				if err := rot(p); err != nil {
					return err
				}
			}
			// An app saving to a file is not damage, whatever the hash says.
			later := time.Now().Add(time.Hour)
			if err := rot(edited); err != nil {
				return err
			}
			if err := os.Chtimes(edited, later, later); err != nil {
				return err
			}

			lc, err := s.checkLibrary()
			if err != nil {
				return err
			}
			c.expect(lc["damaged"] == 2.0 && lc["repairable"] == 2.0, "want 2 damaged, both repairable: %v", lc)
			c.note("found %v damaged, %v changed by another app", lc["damaged"], lc["changed"])
			m, err := s.call(`{"command":"library_report"}`)
			if err != nil {
				return err
			}
			first, _ := m["problems"].([]any)
			c.expect(len(first) >= 3, "library_report: %v", m)

			if m, err = s.call(`{"command":"repair_photos","expected":1}`); err != nil {
				return err
			}
			c.expect(m["error"] == "selection_changed", "a wrong count must change nothing: %v", m)
			if m, err = s.call(`{"command":"repair_photos","expected":2}`); err != nil {
				return err
			}
			c.expect(m["repaired"] == 2.0 && m["failed"] == 0.0, "repair: %v", m)
			for p, h := range want {
				got, err := hasher.HashFile(p)
				c.expect(err == nil && got == h, "%s was not restored (%v)", p, err)
			}
			if lc, err = s.checkLibrary(); err != nil {
				return err
			}
			c.expect(lc["damaged"] == 0.0 && lc["library_checked_at"] != "" && lc["backup_checked_at"] != "",
				"after the repair: %v", lc)
			c.note("both repaired from the good copy; the damaged files are in the Trash")
			return nil
		},
	},
}

// rot changes one byte of a file but not its dates, like a failing disk.
func rot(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	b[len(b)/2] ^= 1
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	return os.Chtimes(path, fi.ModTime(), fi.ModTime())
}

// checkLibrary clicks "Check now" and waits for the result.
func (s *sim) checkLibrary() (map[string]any, error) {
	if m, err := s.command("check_library"); err != nil || m["ok"] != true {
		return nil, fmt.Errorf("check_library: %v %v", m, err)
	}
	done := func() bool {
		log, _ := os.ReadFile(filepath.Join(s.photos, "framelog.log"))
		return strings.Count(string(log), "library check: read ") > s.checks
	}
	for i := 0; i < 600 && !done(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !done() {
		return nil, fmt.Errorf("the library check did not finish")
	}
	s.checks++
	for i := 0; i < 100; i++ { // the counts follow the log line
		st, err := s.command("status")
		if err != nil {
			return nil, err
		}
		if lc, _ := st["library_check"].(map[string]any); lc != nil && lc["running"] == false {
			return lc, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, fmt.Errorf("the library check is still running")
}

// IDs lists every scenario ID in run order.
func IDs() []string {
	out := make([]string, len(scenarios))
	for i, sc := range scenarios {
		out[i] = sc.id
	}
	return out
}
