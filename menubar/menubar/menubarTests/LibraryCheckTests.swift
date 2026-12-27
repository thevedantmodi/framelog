import XCTest

@testable import menubar

final class LibraryCheckTests: XCTestCase {
    private let now = ISO8601DateFormatter().date(from: "2026-12-20T12:00:00Z")!

    func testParsing() {
        XCTAssertNil(LibraryCheckInfo(json: nil), "an older core sends nothing")
        let c = LibraryCheckInfo(json: [
            "running": true, "place": "backup", "done": 30, "total": 120, "damaged": 2, "repairable": 1,
            "library_checked_at": "2026-12-17T12:00:00Z",
        ])
        XCTAssertEqual(c?.fraction, 0.25)
        XCTAssertEqual(c?.repairable, 1)
        XCTAssertEqual(LibraryCheckInfo().fraction, 0)

        XCTAssertNil(LibraryProblem.list(json: ["ok": false]))
        let problems = LibraryProblem.list(json: [
            "ok": true, "problems": [["path": "/o/a.arw", "place": "library", "state": "damaged", "repairable": true]],
        ])
        XCTAssertEqual(problems?.first?.name, "a.arw")
        XCTAssertEqual(
            problemExplanation(problems![0], driveName: "Nate"), "Damaged on this Mac. Nate can replace it")
    }

    func testSettingsValue() {
        var c = LibraryCheckInfo()
        XCTAssertEqual(libraryCheckValue(c, now: now), "Not done yet")
        c.libraryCheckedAt = "2026-12-17T12:00:00Z"
        XCTAssertEqual(libraryCheckValue(c, now: now), "3 days ago")
        (c.running, c.done, c.total) = (true, 1, 4)
        XCTAssertEqual(libraryCheckValue(c, now: now), "25%")
        c.damaged = 2
        XCTAssertEqual(libraryCheckValue(c, now: now), "2 damaged")
    }

    func testMessages() {
        XCTAssertNil(checkLibraryMessage(["ok": true]))
        XCTAssertEqual(checkLibraryMessage(["ok": false, "error": "ingest_paused"]), "Resume Framelog first")
        XCTAssertEqual(repairMessage(["ok": true, "repaired": 1, "failed": 0], driveName: "Nate"), "Repaired 1 file")
        XCTAssertEqual(
            repairMessage(["ok": false, "error": "backup_not_connected"], driveName: "Nate"), "Connect Nate first")
        XCTAssertEqual(ejectMessage(["ok": true], volume: "0x21"), "You can take 0x21 out now")
        XCTAssertTrue(ejectMessage(["ok": false, "error": "eject_failed"], volume: "0x21").contains("in use"))
    }

    func testIsNewer() {
        XCTAssertTrue(isNewer("1.0.1", than: "1.0.0"))
        XCTAssertTrue(isNewer("1.10.0", than: "1.9.2"), "numbers, not text")
        XCTAssertTrue(isNewer("2.0", than: "1.9.9"))
        XCTAssertFalse(isNewer("1.0.0", than: "1.0.0"))
        XCTAssertFalse(isNewer("1.0", than: "1.0.0"))
        XCTAssertFalse(isNewer("0.25.0", than: "1.0.0"))
        XCTAssertFalse(isNewer("1.0.1", than: "dev"))
        XCTAssertFalse(isNewer("", than: "1.0.0"))
    }

    func testReleaseVersion() {
        XCTAssertEqual(releaseVersion(Data(#"{"tag_name":"v1.1.0"}"#.utf8)), "1.1.0")
        XCTAssertNil(releaseVersion(Data(#"{"message":"rate limited"}"#.utf8)))
        XCTAssertNil(releaseVersion(Data("offline".utf8)))
    }
}
