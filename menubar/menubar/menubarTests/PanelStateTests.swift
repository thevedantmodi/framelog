import XCTest

@testable import menubar

final class PanelStateTests: XCTestCase {
    private let now = ISO8601DateFormatter().date(from: "2026-12-20T12:00:00Z")!
    private func ago(_ seconds: TimeInterval) -> String {
        ISO8601DateFormatter().string(from: now - seconds)
    }

    private func card(
        safe: Bool = true, backup: String = "verified", problems: [String] = [], bad: Int = 0,
        finished: TimeInterval = 60
    ) -> CardInfo {
        CardInfo(
            id: 9, volumeName: "0x21", finishedAt: ago(finished), safeToFormat: safe,
            filesTotal: 141, bytesTotal: 0, filesVerified: 141 - bad, filesProblem: bad,
            filesNew: 141, filesExisting: 0, fileTypes: "ARW 140 · MP4 1",
            cameraModels: "ILCE-7CM2", backupState: backup, problems: problems, reportPath: "/r.txt")
    }

    private func preview(new: Int = 76, inLibrary: Int = 1877, checked: TimeInterval = 0, name: String = "0x21")
        -> PreviewInfo
    {
        PreviewInfo(
            volumeName: name, checkedAt: ago(checked), filesTotal: new + inLibrary, filesNew: new,
            bytesNew: 0, filesInLibrary: inLibrary, filesIgnored: 0, filesUnhandled: 0,
            newFileTypes: new > 0 ? "ARW \(new)" : "")
    }

    private func backup(pending: Bool = false, outcome: String = "ok", error: String = "") -> BackupInfo {
        var b = BackupInfo(
            pending: pending, lastOutcome: outcome, lastError: error, lastRunAt: "",
            lastSuccessAt: "", filesFailed: 0)
        b.path = "/Volumes/Nate"
        return b
    }

    private func input() -> PanelInput {
        var s = PanelInput()
        s.hasPolled = true
        s.coreReachable = true
        s.hasCatalog = true
        s.photoCount = 11368
        s.backupConfigured = true
        s.backupMounted = true
        s.backup = backup()
        return s
    }

    private func hero(_ s: PanelInput) -> Hero { makeHero(s, now: now) }

    func testCatalogWarning() {
        var s = input()
        s.backup?.catalogError = "Backup drive is full"
        XCTAssertEqual(hero(s).kind, .attention)
        XCTAssertEqual(hero(s).title, "Catalog isn’t backed up")
        XCTAssertEqual(hero(s).subtitle, "Backup drive is full")
        XCTAssertEqual(hero(s).action, .retryBackup)

        s.backupMounted = false
        XCTAssertEqual(hero(s).kind, .ready, "Retry can't help without the drive")

        s = input()
        s.backup = backup(pending: true, outcome: "failed", error: "Backup drive is full")
        s.backup?.catalogError = "Backup drive is full"
        XCTAssertEqual(hero(s).title, "Backup isn’t finished", "missing photos matter more")
    }

    func testEjectWhileTheCardIsIn() {
        var s = input()
        s.lastCard = card()
        XCTAssertEqual(hero(s).action, .openReceipt, "the card is out already")
        s.preview = preview(checked: 300)
        XCTAssertEqual(hero(s).action, .ejectCard)
        XCTAssertTrue(
            makeRows(s, hero: hero(s)).contains { $0.target == .lastReceipt }, "the receipt stays one click away")
        s.lastCard = card(safe: false, problems: ["x"], bad: 1)
        XCTAssertNotEqual(hero(s).action, .ejectCard)
    }

    func testDamagedFiles() {
        var s = input()
        s.libraryCheck = LibraryCheckInfo(damaged: 1, repairable: 1)
        XCTAssertEqual(hero(s).title, "1 damaged file found")
        XCTAssertEqual(hero(s).subtitle, "Your other copy can replace it")
        XCTAssertEqual(hero(s).action, .openLibraryCheck)
        s.lastCard = card()
        XCTAssertEqual(hero(s).kind, .safe, "a card that was just checked comes first")
    }

    func testUpdateRow() {
        var s = input()
        XCTAssertFalse(makeRows(s, hero: hero(s)).contains { $0.target == .update })
        s.updateVersion = "1.1.0"
        XCTAssertEqual(makeRows(s, hero: hero(s)).last?.label, "Framelog 1.1.0 is out")
        s.lastCard = card()
        XCTAssertFalse(makeRows(s, hero: hero(s)).contains { $0.target == .update }, "not during a verdict")
    }

    // MARK: Core states

    func testCoreStates() {
        XCTAssertEqual(hero(PanelInput()).kind, .connecting)
        var s = input()
        s.coreReachable = false
        XCTAssertEqual(hero(s).kind, .stopped)
        XCTAssertEqual(hero(s).action, .restartCore)
        s.hasCatalog = false
        XCTAssertEqual(hero(s).kind, .notInstalled)
        XCTAssertEqual(hero(s).action, .installCore)
    }

    func testReadyAndPaused() {
        var s = input()
        XCTAssertEqual(hero(s).title, "Ready for a card")
        s.photoCount = 0
        XCTAssertEqual(hero(s).subtitle, "No photos imported yet")
        s.isPaused = true
        XCTAssertEqual(hero(s).kind, .paused)
        s.activity = ActivityInfo(phase: "copying", volume: "0x21", done: 1, total: 2, currentFile: nil)
        XCTAssertEqual(hero(s).kind, .working, "a run already going finishes, so show it")
    }

    func testPollInterval() {
        XCTAssertEqual(pollInterval(busy: false, panelOpen: false), 15)
        XCTAssertEqual(pollInterval(busy: true, panelOpen: false), 2)
        XCTAssertEqual(pollInterval(busy: false, panelOpen: true), 2)
    }

    // MARK: Working

    func testWorkingText() {
        func text(_ phase: String, _ done: Int, _ total: Int, _ volume: String? = nil) -> [String] {
            var s = input()
            s.activity = ActivityInfo(phase: phase, volume: volume, done: done, total: total, currentFile: nil)
            let h = hero(s)
            return [h.title, h.subtitle]
        }
        XCTAssertEqual(text("copying", 3, 10, "0x21"), ["Copying from 0x21", "3 of 10"])
        XCTAssertEqual(text("backing_up", 0, 0), ["Backing up to Nate", "Finding what’s missing"])
        XCTAssertEqual(text("backing_up", 7, 0), ["Backing up to Nate", "7 copied so far"])
        XCTAssertEqual(text("scanning", 0, 0), ["Looking at the card", "Finding what’s new"])
    }

    func testSteps() {
        let steps = makeSteps(
            phases: ["scanning", "copying", "importing", "backing_up", "verifying"], current: "backing_up")
        XCTAssertEqual(steps.map(\.label), ["Copy", "Import", "Back up", "Verify"])
        XCTAssertEqual(steps.map(\.state), [.done, .done, .current, .next])
        XCTAssertEqual(
            makeSteps(phases: ["scanning", "copying", "importing"], current: "scanning").map(\.state),
            [.next, .next])
        XCTAssertTrue(makeSteps(phases: ["verifying"], current: "verifying").isEmpty)
    }

    // MARK: Cards

    func testFound() {
        var s = input()
        s.preview = preview()
        XCTAssertEqual(hero(s).title, "76 new on 0x21")
        XCTAssertEqual(hero(s).subtitle, "\(1877.formatted()) already imported")
        s.preview = preview(new: 0)
        XCTAssertEqual(hero(s).title, "Nothing new on 0x21")
        s.preview = preview(new: 0, inLibrary: 0)
        XCTAssertEqual(hero(s).title, "0x21 is empty")
    }

    func testSafeCard() {
        var s = input()
        s.lastCard = card()
        let h = hero(s)
        XCTAssertEqual(h.kind, .safe)
        XCTAssertEqual(h.title, "0x21 is safe to format")
        XCTAssertEqual(h.subtitle, "141 files, every copy matches")
        XCTAssertEqual(makeRows(s, hero: h).map(\.value), ["141 of 141", "141 of 141"])
        s.lastCard?.backupState = "not_configured"
        XCTAssertEqual(hero(s).subtitle, "141 files, copied to this Mac only")
        s.lastCard?.filesIgnored = 3
        XCTAssertTrue(hero(s).subtitle.hasSuffix("3 skipped by file type"), "formatting deletes them")
    }

    func testVerdictAges() {
        var s = input()
        s.lastCard = card(finished: 3600)
        XCTAssertEqual(hero(s).kind, .ready, "an old safe verdict steps aside")
        XCTAssertEqual(makeRows(s, hero: hero(s)).first?.value, "Safe to format")
        s.preview = preview(checked: 4000)
        XCTAssertEqual(hero(s).kind, .safe, "but stays while that card is still in")
        s.preview = nil
        s.lastCard = card(safe: false, backup: "drive_missing", finished: 3600)
        XCTAssertEqual(hero(s).kind, .attention, "a warning lasts a day")
        s.lastCard?.finishedAt = ago(2 * 86400)
        XCTAssertEqual(hero(s).kind, .ready)
    }

    func testUnsafeCardIsNeverShownAsSafe() {
        for state in ["verified", "not_configured", "drive_missing", "incomplete", ""] {
            var s = input()
            s.lastCard = card(safe: false, backup: state, bad: 1)
            XCTAssertEqual(hero(s).kind, .attention, state)
            XCTAssertEqual(hero(s).title, "Don’t format 0x21 yet", state)
        }
    }

    func testUnsafeActions() {
        var s = input()
        s.lastCard = card(safe: false, backup: "drive_missing")
        XCTAssertEqual(hero(s).subtitle, "Backup drive not connected, so it wasn’t checked")
        XCTAssertEqual(hero(s).action, .retryBackup)

        s.lastCard = card(safe: false, backup: "incomplete", problems: ["2 files are missing"], bad: 2)
        XCTAssertEqual(hero(s).subtitle, "2 files are missing")
        XCTAssertEqual(hero(s).action, .retryBackup)
        XCTAssertEqual(makeRows(s, hero: hero(s)).map(\.value), ["See receipt", "See receipt"])

        // A damaged copy can't be fixed by backing up again.
        s.receipt = ReceiptInfo(
            card: s.lastCard!, libraryVerified: 140, backupVerified: 139,
            files: [ReceiptFile(path: "A.ARW", size: 1, state: "backup_mismatch", library: "", detail: "")])
        XCTAssertEqual(hero(s).action, .openReceipt)
        s.preview = preview(checked: 100)
        XCTAssertEqual(hero(s).action, .checkCard)
        let rows = makeRows(s, hero: hero(s))
        XCTAssertEqual(rows.map(\.value), ["140 of 141", "139 of 141"])
        XCTAssertEqual(rows.map(\.tone), [.warning, .warning])
    }

    // MARK: Backup

    func testBackupNeedsUser() {
        var s = input()
        s.backup = backup(pending: true, outcome: "failed", error: "Backup drive is full")
        XCTAssertEqual(hero(s).kind, .attention)
        XCTAssertEqual(hero(s).subtitle, "Backup drive is full")
        s.backup = backup(pending: true, outcome: "drive_missing")
        XCTAssertEqual(hero(s).action, .retryBackup, "the drive is back and behind")
        s.backupMounted = false
        XCTAssertEqual(hero(s).kind, .ready, "an unplugged drive alone is normal")
        XCTAssertEqual(makeRows(s, hero: hero(s)).last?.value, "Not connected")
    }

    func testDriveRowOpensBackupFolder() {
        var s = input()
        func target() -> RowTarget? { makeRows(s, hero: hero(s)).last?.target }
        XCTAssertEqual(target(), .backupFolder)
        s.lastCard = card()
        XCTAssertEqual(target(), .backupFolder, "every copy is there")
        s.lastCard = card(safe: false, backup: "incomplete", bad: 2)
        XCTAssertEqual(target(), .lastReceipt, "say which copies are missing")
        s.lastCard = nil
        s.backupMounted = false
        XCTAssertEqual(target(), RowTarget.none)
        s.backupConfigured = false
        XCTAssertEqual(target(), .chooseDrive)
    }

    func testBackupFolder() {
        XCTAssertEqual(backupFolder(path: "/Volumes/Nate", exists: { _ in true }), "/Volumes/Nate/originals")
        XCTAssertEqual(backupFolder(path: "/Volumes/Nate", exists: { $0 == "/Volumes/Nate" }), "/Volumes/Nate")
        XCTAssertNil(backupFolder(path: "/Volumes/Nate", exists: { _ in false }))
        XCTAssertNil(backupFolder(path: "", exists: { _ in true }))
    }

    func testDriveName() {
        XCTAssertEqual(backupDriveName(path: "/Volumes/Nate"), "Nate")
        XCTAssertEqual(backupDriveName(path: "/Volumes/Nate/Photos"), "Nate")
        XCTAssertEqual(backupDriveName(path: "/Users/me/Backup"), "Backup")
        XCTAssertEqual(backupDriveName(path: ""), "Backup drive")
    }

    // MARK: Receipt

    func testReceiptParsing() throws {
        let r = try XCTUnwrap(
            ReceiptInfo(json: [
                "ok": true, "card": ["id": 9, "volume_name": "0x21"], "library_verified": 2,
                "backup_verified": 1,
                "files": [
                    ["path": "DCIM/100MSDCF/B.ARW", "size": 5, "state": "backup_missing"],
                    ["path": "DCIM/100MSDCF/A.ARW", "size": 5, "state": "verified", "library": "/l/x_1d.arw"],
                    ["path": "DCIM/100MSDCF/C.WAV", "size": 5, "state": "ignored"],
                ],
            ]))
        XCTAssertEqual(r.problems.map(\.name), ["B.ARW"])
        XCTAssertEqual(fileExplanation(r.files[0], driveName: "Nate"), "Not on Nate yet")
        XCTAssertEqual(fileExplanation(r.files[1], driveName: "Nate"), "In library as x_1d.arw")
        XCTAssertNil(ReceiptInfo(json: ["ok": false, "error": "unknown_command"]), "older core")
        XCTAssertNil(ReceiptInfo(json: nil))
    }

    func testShotText() {
        var c = card()
        XCTAssertNil(shotText(c))
        c.captureFirst = "2026:12:18 19:24:55"
        c.captureLast = "2026:12:18 20:00:00"
        let oneDay = shotText(c)
        XCTAssertNotNil(oneDay)
        c.captureLast = "2026:12:20 14:52:32"
        XCTAssertNotEqual(shotText(c), oneDay)
    }
}
