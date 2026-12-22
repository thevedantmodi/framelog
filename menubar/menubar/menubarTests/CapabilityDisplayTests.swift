import XCTest

@testable import menubar

final class CapabilityDisplayTests: XCTestCase {
    // MARK: capabilityWarnings

    func testWarnings_allCapabilitiesPresent() {
        let caps: [String: Any] = [
            "sd_card_watch": true, "backup": true,
            "ac_power_gate": true, "lightroom_check": true,
        ]
        XCTAssertEqual(capabilityWarnings(caps), [])
    }

    func testWarnings_missingBinariesEachProduceOneWarning() {
        let caps: [String: Any] = [
            "sd_card_watch": false, "backup": false,
            "ac_power_gate": false, "lightroom_check": false,
        ]
        let warnings = capabilityWarnings(caps)
        // backup is deliberately absent — the backup row says it.
        XCTAssertEqual(warnings, [
            "SD card detection off — diskutil missing",
            "AC-power check off — pmset missing",
            "Lightroom check off — pgrep missing",
        ])
    }

    func testWarnings_nilOrEmptyCapabilitiesStayQuiet() {
        // Older daemons without the capabilities field must not warn.
        XCTAssertEqual(capabilityWarnings(nil), [])
        XCTAssertEqual(capabilityWarnings([:]), [])
    }
}
