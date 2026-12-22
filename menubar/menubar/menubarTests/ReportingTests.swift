import XCTest

@testable import menubar

final class ReportingTests: XCTestCase {
    private func card(
        safe: Bool = true, backup: String = "verified", problems: [String] = [],
        total: Int = 412, verified: Int = 412
    ) -> CardInfo {
        CardInfo(
            id: 1, volumeName: "Untitled", finishedAt: "", safeToFormat: safe,
            filesTotal: total, bytesTotal: 0, filesVerified: verified,
            filesProblem: total - verified, filesNew: 400, filesExisting: 12,
            fileTypes: "ARW 206 · JPG 206", cameraModels: "ILCE-7CM2",
            backupState: backup, problems: problems, reportPath: "/r.txt")
    }

    // MARK: Parsing

    func testCardInfo_parsesStatusJSON() throws {
        let json: [String: Any] = [
            "id": 7, "volume_name": "Untitled", "safe_to_format": false,
            "files_total": 3, "bytes_total": NSNumber(value: Int64(64_000_000_000)),
            "files_verified": 2, "files_problem": 1, "backup_state": "incomplete",
            "problems": ["1 file is not on the backup drive yet"], "report_path": "",
        ]
        let c = try XCTUnwrap(CardInfo(json: json))
        XCTAssertEqual(c.id, 7)
        XCTAssertFalse(c.safeToFormat)
        XCTAssertEqual(c.bytesTotal, 64_000_000_000)
        XCTAssertEqual(c.problems.count, 1)
        XCTAssertEqual(c.filesReused, 0, "older daemon")
        XCTAssertEqual(CardInfo(json: ["id": 3, "files_reused": 7])?.filesReused, 7)
        XCTAssertNil(c.reportPath, "empty report_path should be nil")
    }

    func testCardInfo_missingOrOldDaemonIsNil() {
        XCTAssertNil(CardInfo(json: nil))
        XCTAssertNil(CardInfo(json: ["volume_name": "x"]), "no id → not a report")
    }

    func testActivityInfo_parses() throws {
        let a = try XCTUnwrap(
            ActivityInfo(json: [
                "phase": "copying", "volume": "Untitled", "done": 12, "total": 340,
                "current_file": "DSC00012.ARW",
            ]))
        XCTAssertTrue(a.isBusy)
        XCTAssertEqual(a.currentFile, "DSC00012.ARW")
        XCTAssertNil(ActivityInfo(json: nil))
    }

    // MARK: Card report

    func testCardHistoryParsing() {
        let json: [String: Any] = [
            "ok": true,
            "cards": [["id": 9, "volume_name": "A", "safe_to_format": true], ["id": 8, "volume_name": "B"]],
        ]
        XCTAssertEqual(CardInfo.history(json: json).map(\.id), [9, 8])
        XCTAssertEqual(CardInfo.history(json: ["ok": false, "error": "unknown_command"]).count, 0)
        XCTAssertEqual(CardInfo.history(json: nil).count, 0)
    }

    func testNotificationOpenPath() {
        XCTAssertEqual(notificationOpenPath(["openPath": "/r.txt"], fileExists: { _ in true }), "/r.txt")
        XCTAssertNil(notificationOpenPath(["openPath": "/gone.txt"], fileExists: { _ in false }))
        XCTAssertNil(notificationOpenPath([:], fileExists: { _ in true }))
    }

    func testCardNotification() {
        let ok = cardNotification(card())
        XCTAssertEqual(ok.title, "Untitled is safe to format")
        XCTAssertEqual(
            ok.body,
            "412 files — every one found intact in your library and the backup drive, checked byte-for-byte. Click for the receipt."
        )

        var noReceipt = card(backup: "not_configured")
        noReceipt.reportPath = nil
        noReceipt.bytesTotal = 23_400_000_000
        XCTAssertEqual(
            cardNotification(noReceipt).body,
            "412 files, \(byteString(23_400_000_000)) — every one found intact in your library, checked byte-for-byte.")

        var reused = card()
        reused.filesReused = 380
        XCTAssertEqual(
            cardNotification(reused).body,
            "412 files — every one found intact in your library and the backup drive (380 unchanged since the last check). Click for the receipt."
        )

        let bad = cardNotification(card(safe: false, problems: ["first", "second", "third"]))
        XCTAssertEqual(bad.title, "Don't format Untitled yet")
        XCTAssertEqual(bad.body, "first (+2 more)")
    }

    // MARK: Backup

    private func backup(_ outcome: String, pending: Bool, error: String = "") -> BackupInfo {
        BackupInfo(
            pending: pending, lastOutcome: outcome, lastError: error,
            lastRunAt: "2026-11-07T10:00:00Z", lastSuccessAt: "", filesFailed: 2)
    }

    func testBackupProblemLine() {
        XCTAssertNil(backupProblemLine(backup("failed", pending: true), configured: false))
        XCTAssertEqual(
            backupProblemLine(backup("failed", pending: true, error: "Backup drive is full"), configured: true),
            "Backup failed: Backup drive is full")
        XCTAssertEqual(
            backupProblemLine(backup("drive_missing", pending: true), configured: true),
            "Backup waiting — drive wasn't connected")
        XCTAssertNil(backupProblemLine(backup("ok", pending: false), configured: true))
        XCTAssertEqual(
            backupProblemLine(backup("ok", pending: true), configured: true),
            "Backup pending — not all photos are on the drive yet")
    }

    func testBackupKeptOriginalsLine() {
        var b = backup("ok", pending: false)
        b.filesKept = 159
        XCTAssertEqual(
            backupProblemLine(b, configured: true),
            "159 library files were changed by another app — the backup kept the originals")
        b.filesKept = 1
        XCTAssertEqual(
            backupProblemLine(b, configured: true),
            "1 library file was changed by another app — the backup kept the original")
        XCTAssertNil(backupFailureNotification(b), "kept originals is not a failure")
        XCTAssertEqual(BackupInfo(json: ["last_outcome": "ok", "files_kept": 3])?.filesKept, 3)
        XCTAssertEqual(BackupInfo(json: ["last_outcome": "ok"])?.filesKept, 0, "older daemon")
    }

    func testCatalogBackupWarning() {
        var b = backup("ok", pending: false)
        XCTAssertNil(catalogProblemLine(b, configured: true))
        XCTAssertNil(catalogFailureNotification(b, previousError: ""))
        b.catalogError = "Backup drive is full"
        XCTAssertEqual(
            catalogProblemLine(b, configured: true), "Catalog not backed up: Backup drive is full")
        XCTAssertNil(catalogProblemLine(b, configured: false))
        XCTAssertNil(backupProblemLine(b, configured: true), "the photos are fine")
        XCTAssertEqual(
            catalogFailureNotification(b, previousError: "")?.body,
            "Backup drive is full. This is separate from your photos.")
        XCTAssertNil(catalogFailureNotification(b, previousError: "Backup drive is full"), "once only")

        XCTAssertEqual(BackupInfo(json: ["catalog_error": "x"])?.catalogError, "x")
        XCTAssertEqual(BackupInfo(json: ["last_outcome": "ok"])?.catalogError, "", "older daemon")
        XCTAssertEqual(
            backupNowMessage(["ok": true, "outcome": "ok", "catalog_error": "Backup drive is full"]),
            "Photos backed up, but not the catalog: Backup drive is full")
    }

    func testBackupFailureNotification() {
        XCTAssertNil(backupFailureNotification(backup("ok", pending: false)))
        let n = backupFailureNotification(backup("failed", pending: true, error: "Backup drive is full"))
        XCTAssertEqual(n?.title, "Backup failed")
        XCTAssertEqual(n?.body, "Backup drive is full (2 files not backed up)")
    }

    // MARK: Command results

    func testVerifyResultMessage() {
        XCTAssertEqual(verifyResultMessage(nil), "Core didn't respond")
        XCTAssertEqual(
            verifyResultMessage(["ok": false, "error": "no_card"]), "No camera card is mounted")
        XCTAssertEqual(
            verifyResultMessage([
                "ok": true, "card": ["id": 1, "volume_name": "Untitled", "safe_to_format": true],
            ]), "Untitled is safe to format")
    }

    func testBackupNowMessage() {
        XCTAssertEqual(
            backupNowMessage(["ok": true, "outcome": "ok", "files_copied": 1]),
            "Backup complete — 1 file copied")
        XCTAssertEqual(
            backupNowMessage(["ok": true, "outcome": "failed", "backup_error": "Backup drive is full"]),
            "Backup failed: Backup drive is full")
        XCTAssertEqual(
            backupNowMessage(["ok": false, "error": "backup_not_configured"]), "No backup drive is set")
    }

    func testIngestNowMessage() {
        XCTAssertEqual(ingestNowMessage(nil), "Core didn't respond")
        XCTAssertEqual(
            ingestNowMessage(["ok": true, "imported": 0, "skipped": 0, "failed": 0]),
            "Nothing to import")
        XCTAssertEqual(
            ingestNowMessage(["ok": true, "imported": 1, "skipped": 0, "failed": 0]),
            "Imported 1 file")
        XCTAssertEqual(
            ingestNowMessage(["ok": true, "imported": 3, "skipped": 1, "failed": 2]),
            "Imported 3 files · 1 skipped · 2 failed — see log")
        XCTAssertEqual(
            ingestNowMessage(["ok": false, "error": "ingest_already_running"]),
            "Already importing or backing up")
        XCTAssertEqual(
            ingestNowMessage(["ok": false, "error": "ingest_paused"]), "Framelog is paused")
        XCTAssertEqual(
            ingestNowMessage(["ok": false, "error": "internal_error"]), "Ingest failed — see log")
    }

    func testOutgestNowMessage() {
        XCTAssertEqual(outgestNowMessage(nil), "Core didn't respond")
        XCTAssertEqual(
            outgestNowMessage(["ok": true, "moved": 0, "skipped": 0, "failed": 0]),
            "No exports to file")
        XCTAssertEqual(
            outgestNowMessage(["ok": true, "moved": 2, "skipped": 0, "failed": 0]), "Filed 2 files")
        XCTAssertEqual(
            outgestNowMessage(["ok": true, "moved": 0, "skipped": 3, "skipped_different": 3, "failed": 0]),
            "3 exports not filed: a different version is already there. See log")
        XCTAssertEqual(
            outgestNowMessage(["ok": true, "moved": 1, "skipped": 3, "skipped_different": 1, "failed": 1]),
            "Filed 1 file · 1 failed · 2 already filed · 1 export not filed: a different version is already there. See log"
        )
        XCTAssertEqual(
            outgestNowMessage(["ok": true, "moved": 0, "skipped": 3, "failed": 0]),
            "3 skipped, name already filed", "older core")
        XCTAssertEqual(
            outgestNowMessage(["ok": false, "error": "outgest_already_running"]),
            "Already filing exports")
        XCTAssertEqual(
            outgestNowMessage(["ok": false, "error": "outgest_paused"]), "Framelog is paused")
    }

    // MARK: Card preview

    private func preview(new: Int, inLibrary: Int, checkedAt: String = "2026-11-07T18:00:00Z")
        -> PreviewInfo
    {
        PreviewInfo(
            volumeName: "Untitled", checkedAt: checkedAt, filesTotal: new + inLibrary,
            filesNew: new, bytesNew: 0, filesInLibrary: inLibrary, filesIgnored: 0,
            filesUnhandled: 0, newFileTypes: "ARW 2")
    }

    func testPreviewInfo_parses() throws {
        let p = try XCTUnwrap(
            PreviewInfo(json: [
                "volume_name": "Untitled", "files_total": 5, "files_new": 2,
                "bytes_new": NSNumber(value: Int64(8_100_000_000)), "files_in_library": 3,
            ]))
        XCTAssertEqual(p.filesNew, 2)
        XCTAssertEqual(p.bytesNew, 8_100_000_000)
        XCTAssertNil(PreviewInfo(json: nil))
    }

    func testPreviewNotification() {
        let n = previewNotification(preview(new: 2, inLibrary: 3))
        XCTAssertEqual(n.title, "Untitled inserted")
        XCTAssertEqual(n.body, "2 new files to import, 3 already in your library.")
        XCTAssertEqual(previewNotification(preview(new: 0, inLibrary: 1)).title, "Untitled: nothing new")
    }

    func testPreviewHiddenOnceThatRunsReportExists() {
        var c = card()
        c.finishedAt = "2026-11-07T18:05:00Z"
        XCTAssertFalse(shouldShowPreview(preview(new: 1, inLibrary: 0), lastCard: c))
        XCTAssertTrue(
            shouldShowPreview(preview(new: 1, inLibrary: 0, checkedAt: "2026-11-07T19:00:00Z"), lastCard: c))
        XCTAssertTrue(shouldShowPreview(preview(new: 1, inLibrary: 0), lastCard: nil))
    }

    // MARK: File types

    private let types = [
        FileTypeInfo(ext: ".arw", label: "Sony RAW", enabled: true, custom: false),
        FileTypeInfo(ext: ".jpg", label: "JPEG", enabled: true, custom: false),
        FileTypeInfo(ext: ".wav", label: "WAV audio", enabled: false, custom: false),
    ]

    func testFileTypeList_parses() {
        let list = FileTypeInfo.list(json: [
            ["ext": ".arw", "label": "Sony RAW", "enabled": true],
            ["label": "no ext"],
        ])
        XCTAssertEqual(list.count, 1)
        XCTAssertEqual(list[0].label, "Sony RAW")
    }

    func testToggle() {
        XCTAssertEqual(importTypesAfterToggling(types, ext: ".jpg"), [".arw"])
        XCTAssertEqual(importTypesAfterToggling(types, ext: ".wav"), [".arw", ".jpg", ".wav"])
        let one = [FileTypeInfo(ext: ".arw", label: "", enabled: true, custom: false)]
        XCTAssertNil(importTypesAfterToggling(one, ext: ".arw"), "can't switch off the last type")
    }

    func testAddTyped() {
        XCTAssertEqual(importTypesAdding(types, typed: " INSV "), [".arw", ".insv", ".jpg"])
        XCTAssertEqual(importTypesAdding(types, typed: ".braw"), [".arw", ".braw", ".jpg"])
        XCTAssertNil(importTypesAdding(types, typed: "../x"))
        XCTAssertNil(importTypesAdding(types, typed: ""))
    }

    func testImportTypesPayload() {
        XCTAssertEqual(
            importTypesPayload([".arw"]), #"{"command":"set_import_types","types":[".arw"]}"#)
        XCTAssertEqual(importTypesPayload(nil), #"{"command":"set_import_types","types":null}"#)
    }

    func testSetImportTypesMessage() {
        XCTAssertNil(setImportTypesMessage(["ok": true]))
        XCTAssertEqual(
            setImportTypesMessage(["ok": false, "error": "invalid_file_type"]),
            "That file type can't be imported")
        XCTAssertEqual(setImportTypesMessage(nil), "Core didn't respond")
    }
}
