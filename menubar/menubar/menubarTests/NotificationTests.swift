import XCTest

@testable import menubar

final class NotificationTests: XCTestCase {
    func testImportedMessage() {
        XCTAssertEqual(importedMessage(3), "Imported 3 new photos")
        XCTAssertEqual(importedMessage(1), "Imported 1 new photo")
    }
}
