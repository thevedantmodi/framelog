import XCTest

@testable import menubar

final class UploadTests: XCTestCase {
    func testAlreadyUploadedRowsAreArchived() {
        let rows = uploadRows([
            "files": [
                ["path": "/a.jpg", "result": "new"], ["path": "/b.jpg", "result": "already_uploaded"],
                ["path": "/c.jpg", "result": "unsupported"],
            ]
        ])
        let split = splitArchived(rows)
        XCTAssertEqual(split.shown.map(\.path), ["/a.jpg", "/c.jpg"])
        XCTAssertEqual(split.archived.map(\.path), ["/b.jpg"])
    }

    func testMainScreenRowValue() {
        XCTAssertEqual(photoMapsValue(busy: nil, waiting: 0), "Upload…")
        XCTAssertEqual(photoMapsValue(busy: nil, waiting: 3), "3 to review")
        XCTAssertEqual(photoMapsValue(busy: "Uploading…", waiting: 3), "Uploading…")
    }

    private let plan: [String: Any] = [
        "ok": true,
        "files": [
            [
                "path": "/p/web/a.jpg", "friendly_name": "a", "suggested_name": "a", "result": "new",
                "has_location": false, "has_date": true, "matches": [],
            ] as [String: Any],
            [
                "path": "/p/web/b-2.jpg", "friendly_name": "b-2", "suggested_name": "b-2",
                "result": "same_shot", "matches": [["friendly_name": "kyoto", "status": "published"]],
            ] as [String: Any],
            ["path": "/p/web/c.mov", "result": "unsupported", "detail": "no videos", "matches": []]
                as [String: Any],
        ],
    ]

    func testSameShotWaitsForAChoice() {
        var rows = uploadRows(plan)
        XCTAssertEqual(rows.map(\.action), [.new, nil, .skip])
        XCTAssertEqual(rows[0].note, "New · no location")
        XCTAssertFalse(canUpload(rows))
        rows[1].action = .replace
        XCTAssertTrue(canUpload(rows))
        let payload = uploadPayload(rows) ?? ""
        XCTAssertTrue(payload.contains("\"friendly_name\":\"kyoto\""))
        XCTAssertFalse(payload.contains("c.mov"))
    }

    func testNothingToSend() {
        var rows = uploadRows(plan)
        for i in rows.indices { rows[i].action = .skip }
        XCTAssertFalse(canUpload(rows))
        XCTAssertNil(uploadPayload(rows))
    }

    func testResultCountsAndEarlyStop() {
        let message = uploadResultMessage([
            "ok": true, "error": "upload_unreachable",
            "results": [["outcome": "uploaded"], ["outcome": "failed"]],
        ])
        XCTAssertTrue(message.hasPrefix("Uploaded 1 · 1 failed"))
        XCTAssertTrue(message.contains("Couldn’t reach the site"))
        XCTAssertEqual(uploadResultMessage(nil), "Core didn’t respond")
    }
}
