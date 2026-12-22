import XCTest

@testable import menubar

final class PanelControllerTests: XCTestCase {
    private let screen = NSRect(x: 0, y: 0, width: 1440, height: 870)
    private let size = NSSize(width: 320, height: 610)

    func testPanelIsCentredUnderTheIcon() {
        let p = panelOrigin(icon: NSRect(x: 700, y: 870, width: 40, height: 30), screen: screen, size: size)
        XCTAssertEqual(p, NSPoint(x: 560, y: 254))
    }

    func testPanelStaysOnScreen() {
        let right = panelOrigin(icon: NSRect(x: 1400, y: 870, width: 30, height: 30), screen: screen, size: size)
        XCTAssertEqual(right.x, 1440 - 320 - 8)
        let second = NSRect(x: -1000, y: 0, width: 1000, height: 500)
        let left = panelOrigin(icon: NSRect(x: -995, y: 500, width: 30, height: 30), screen: second, size: size)
        XCTAssertEqual(left, NSPoint(x: -992, y: 0))
    }
}
