import XCTest

@testable import menubar

final class LibraryCountTests: XCTestCase {
    private func status(_ count: Int, _ last: String) -> [String: Any] {
        ["ok": true, "photo_count": count, "last_import": last]
    }

    func testCoreWinsOverTheCatalogFile() {
        var c = LibraryCount()
        let stale = CatalogSnapshot(photoCount: 5, lastImport: "2026-01-01T00:00:00Z")
        XCTAssertNil(c.update(status: status(8, "2026-01-02T00:00:00Z"), snapshot: stale))
        XCTAssertEqual(c.photoCount, 8)
        XCTAssertEqual(c.lastImport, "2026-01-02T00:00:00Z")
        // The core stops: keep what it said, don't go back to the older file.
        XCTAssertNil(c.update(status: nil, snapshot: stale))
        XCTAssertEqual(c.photoCount, 8)
        // And its return is not an import.
        XCTAssertNil(c.update(status: status(8, "2026-01-02T00:00:00Z"), snapshot: stale))
    }

    func testCatalogFileUntilTheCoreAnswers() {
        var c = LibraryCount()
        let file = CatalogSnapshot(photoCount: 5, lastImport: "2026-01-01T00:00:00Z")
        XCTAssertNil(c.update(status: nil, snapshot: file))
        XCTAssertEqual(c.photoCount, 5)
        XCTAssertNil(c.update(status: ["ok": false, "error": "internal_error"], snapshot: file))
        XCTAssertEqual(c.photoCount, 5)
        XCTAssertNil(c.update(status: status(8, "2026-01-02T00:00:00Z"), snapshot: file))
    }

    func testReportsNewImportsOnly() {
        var c = LibraryCount()
        XCTAssertNil(c.update(status: status(0, ""), snapshot: nil))
        XCTAssertNil(c.lastImport)
        XCTAssertEqual(c.update(status: status(3, "2026-01-01T00:00:00Z"), snapshot: nil), 3)
        XCTAssertNil(c.update(status: status(3, "2026-01-01T00:00:00Z"), snapshot: nil))
        // Removing the newest photos moves both back.
        XCTAssertNil(c.update(status: status(1, "2025-01-01T00:00:00Z"), snapshot: nil))
        XCTAssertEqual(c.photoCount, 1)
    }
}
