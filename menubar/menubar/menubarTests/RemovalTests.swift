import XCTest

@testable import menubar

final class RemovalTests: XCTestCase {
    private let canon: [String: Any] = [
        "ok": true, "photos": 799, "bytes": 25_300_000_000, "file_types": "CR3 799", "on_backup": 799,
    ]

    func testPayloadEscapesPaths() throws {
        let payload = try XCTUnwrap(
            removePhotosPayload(paths: ["/a/\"b\".cr3"], dryRun: false, fromBackup: true, expected: 1))
        XCTAssertFalse(payload.contains("\n"), "one command is one line")
        let json = try JSONSerialization.jsonObject(with: Data(payload.utf8)) as? [String: Any]
        XCTAssertEqual(json?["command"] as? String, "remove_photos")
        XCTAssertEqual(json?["paths"] as? [String], ["/a/\"b\".cr3"])
        XCTAssertEqual(json?["from_backup"] as? Bool, true)
        XCTAssertEqual(json?["dry_run"] as? Bool, false)
        XCTAssertEqual(json?["expected"] as? Int, 1)
    }

    func testPromptOffersTheBackupCopies() {
        let p = removalPrompt(canon, driveName: "Nate", backupConfigured: true, backupMounted: true)
        XCTAssertEqual(p?.photos, 799)
        XCTAssertEqual(p?.title, "Move 799 photos to the Trash?")
        XCTAssertEqual(p?.backupOption, "Also remove 799 copies from Nate")
        XCTAssertEqual(p?.detail.hasPrefix("CR3 799, 25.3 GB."), true)
        XCTAssertEqual(p?.detail.contains("isn’t connected"), false)
    }

    func testPromptWithoutTheDrive() {
        var json = canon
        json["on_backup"] = 0
        let away = removalPrompt(json, driveName: "Nate", backupConfigured: true, backupMounted: false)
        XCTAssertNil(away?.backupOption)
        XCTAssertEqual(away?.detail.contains("Nate isn’t connected"), true)
        let none = removalPrompt(json, driveName: "Backup drive", backupConfigured: false, backupMounted: false)
        XCTAssertEqual(none?.detail.contains("isn’t connected"), false)
    }

    func testNothingToRemove() {
        let empty: [String: Any] = ["ok": true, "photos": 0]
        XCTAssertNil(removalPrompt(empty, driveName: "Nate", backupConfigured: true, backupMounted: true))
        XCTAssertNil(removalPrompt(nil, driveName: "Nate", backupConfigured: true, backupMounted: true))
        XCTAssertEqual(removePhotosMessage(empty), "No photos or videos in that selection")
    }

    func testMessages() {
        XCTAssertEqual(removePhotosMessage(nil), "Core didn’t respond")
        XCTAssertEqual(
            removePhotosMessage(["ok": true, "photos": 1, "removed": 1, "failed": 0]),
            "Moved 1 photo to the Trash")
        XCTAssertEqual(
            removePhotosMessage(["ok": true, "photos": 3, "removed": 1, "failed": 2]),
            "Moved 1 to the Trash · 2 couldn’t be moved and are still in the library. See log")
        XCTAssertEqual(
            removePhotosMessage(["ok": false, "error": "selection_changed"]),
            "Those photos changed in the meantime. Nothing was removed")
    }
}
