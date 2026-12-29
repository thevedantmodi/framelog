#if DEBUG
import AppKit
import Foundation
import SwiftUI

// Debug-only demo: launch with `-FramelogDemo YES` and the app plays a
// scripted card run instead of polling the socket, so the panel can be seen
// without a card. No command reaches the running daemon.
//
//   -FramelogDemo YES            the whole run, on a loop
//   -FramelogDemoState safe      hold one state: ready, found, working, safe,
//                                unplugged, problems, paused, stopped, new,
//                                catalog (its backup failed), damaged, update
//   -FramelogDemoWindow YES      also show the panel in a normal window
//   -FramelogDemoPage receipt    page that window opens on: cards, receipt,
//                                settings, types, library
//
// Not compiled into Release builds.

nonisolated let isDemoMode = UserDefaults.standard.bool(forKey: "FramelogDemo")
private nonisolated let demoState = UserDefaults.standard.string(forKey: "FramelogDemoState")

nonisolated var demoUpdateVersion: String? { demoState == "update" ? "9.0.0" : nil }

private nonisolated let demoEpoch = Date()
private nonisolated let demoCycle: TimeInterval = 150  // run ≈ 62 s, then the verdict

// (phase, start, end, total) — total 0 = unknown, "idle" = gap.
private nonisolated let demoTimeline: [(String, TimeInterval, TimeInterval, Int)] = [
    ("scanning", 0, 4, 0),
    ("copying", 4, 24, 76),
    ("idle", 24, 26, 0),
    ("importing", 26, 40, 76),
    ("idle", 40, 41, 0),
    ("backing_up", 41, 50, 76),
    ("idle", 50, 51, 0),
    ("verifying", 51, 63, 1953),
]

private nonisolated func iso(_ d: Date) -> String { ISO8601DateFormatter().string(from: d) }

private nonisolated func demoCard(
    id: Int, name: String = "Untitled", safe: Bool, backup: String, total: Int = 1953,
    bytes: Int64 = 79_900_000_000, finished: Date, problems: [String] = [], bad: Int = 0
) -> [String: Any] {
    [
        "id": id, "volume_name": name, "safe_to_format": safe,
        "started_at": iso(finished - 437), "finished_at": iso(finished),
        "files_total": total, "bytes_total": bytes, "files_verified": total - bad,
        "files_problem": bad, "files_new": 76, "files_existing": total - 76,
        "file_types": "ARW \(total - 338) · JPG 320 · MP4 18", "camera_models": "ILCE-7CM2",
        "capture_first": "2026:11:07 17:04:14", "capture_last": "2026:12:03 17:46:02",
        "backup_state": backup, "problems": problems, "report_path": "/tmp/framelog-demo.txt",
    ]
}

private nonisolated func demoHistory() -> [[String: Any]] {
    let now = Date()
    let latest: [String: Any]
    switch demoState {
    case "unplugged":
        latest = demoCard(
            id: 9, safe: false, backup: "drive_missing", finished: now - 30,
            problems: ["Backup drive is not connected, so it couldn’t be checked for these files. Connect it and check the card again"])
    case "problems":
        latest = demoCard(
            id: 9, safe: false, backup: "incomplete", finished: now - 30,
            problems: [
                "1 library copy does not match the card byte-for-byte (corrupt copy)",
                "1 file is missing from the backup drive",
            ], bad: 2)
    case "ready", "new", "catalog", "damaged", "update": latest = demoCard(id: 9, safe: true, backup: "verified", finished: now - 90_000)
    default: latest = demoCard(id: 9, safe: true, backup: "verified", finished: now - 30)
    }
    return [
        latest,
        demoCard(
            id: 8, name: "0x21", safe: true, backup: "verified", total: 541, bytes: 7_000_000_000,
            finished: now - 100_000),
        demoCard(
            id: 7, safe: false, backup: "drive_missing", finished: now - 900_000,
            problems: ["Backup drive is not connected"]),
    ]
}

nonisolated func demoSnapshot() -> CatalogSnapshot? {
    demoState == "new"
        ? nil : CatalogSnapshot(photoCount: 11_368, lastImport: iso(Date() - 90_000))
}

nonisolated func demoStatus(now: Date = Date()) -> [String: Any]? {
    let t = now.timeIntervalSince(demoEpoch)
    let cycle = Int(t / demoCycle)
    let into = demoState == nil ? t.truncatingRemainder(dividingBy: demoCycle) : demoCycle - 1

    if demoState == "stopped" || demoState == "new" { return nil }

    var activity: [String: Any] = ["phase": "idle", "done": 0, "total": 0]
    if demoState == "working" {
        activity = [
            "phase": "backing_up", "done": 51, "total": 76, "current_file": "DSC02261.ARW",
            "started_at": iso(now - 40), "volume": "Untitled",
        ]
    } else if let (phase, start, end, total) = demoTimeline.first(where: { into >= $0.1 && into < $0.2 }),
        phase != "idle"
    {
        let done = Int((into - start) / (end - start) * Double(total))
        activity = [
            "phase": phase, "done": done, "total": total,
            "current_file": phase == "scanning" ? "" : String(format: "DSC%05d.ARW", 2210 + done),
            "started_at": iso(demoEpoch + Double(cycle) * demoCycle + start),
        ]
        if ["scanning", "copying", "verifying"].contains(phase) { activity["volume"] = "Untitled" }
    }

    var status: [String: Any] = [
        "paused": demoState == "paused", "backup_configured": true,
        "backup_drive_mounted": demoState != "unplugged",
        "capabilities": ["backup": true],
        "upload": ["url": "https://photos.example.com", "configured": true],
        "backup": ["path": "/Volumes/Nate", "pending": demoState == "unplugged", "last_outcome": "ok",
            "catalog_error": demoState == "catalog" ? "Backup drive is full" : "",
        ],
        "activity": activity,
        "library_check": [
            "running": false, "library_checked_at": iso(now - 6 * 86_400), "backup_checked_at": iso(now - 6 * 86_400),
            "damaged": demoState == "damaged" ? 2 : 0, "repairable": demoState == "damaged" ? 2 : 0,
        ],
        "file_types": [
            ("Sony RAW", ".arw", true), ("Sony HEIF", ".hif", true), ("Canon RAW", ".cr3", true),
            ("JPEG", ".jpg", true), ("HEIF", ".heic", true), ("MP4 video", ".mp4", true),
            ("QuickTime", ".mov", true), ("WAV audio", ".wav", false),
        ].map { ["label": $0.0, "ext": $0.1, "enabled": $0.2, "custom": false] as [String: Any] },
    ]

    // A new report lands when verification ends; the card before it is old.
    var card = demoHistory()[0]
    if demoState == nil {
        card["id"] = 20 + cycle * 2 + (into >= 63 ? 1 : 0)
        let ended = demoEpoch + Double(cycle) * demoCycle + 63
        card["finished_at"] = iso(into >= 63 ? ended : demoEpoch - 90_000)
    }
    status["last_card"] = card
    if demoState == nil && into > 3 && into < 100 || demoState == "found" || demoState == "safe" {
        if demoState == "found" { status["last_card"] = demoHistory()[1] }
        status["card_preview"] =
            [
                "volume_name": "Untitled",
                "checked_at": iso(
                    demoState == nil
                        ? demoEpoch + Double(cycle) * demoCycle + 4 : demoState == "safe" ? now - 437 : now),
                "files_total": 1953, "files_new": 76, "bytes_new": 3_400_000_000,
                "files_in_library": 1877, "new_file_types": "ARW 76",
            ] as [String: Any]
    }
    return status
}

// Answers for the commands the panel sends.
nonisolated func demoReply(_ payload: String) -> [String: Any]? {
    let json = (try? JSONSerialization.jsonObject(with: Data(payload.utf8))) as? [String: Any]
    switch json?["command"] as? String {
    case "card_history": return ["ok": true, "cards": demoHistory()]
    case "card_report":
        let id = json?["id"] as? Int ?? 9
        let card = demoHistory().first { $0["id"] as? Int == id } ?? demoHistory()[0]
        let total = card["files_total"] as? Int ?? 0
        let bad = card["files_problem"] as? Int ?? 0
        let files = (0..<total).map { i -> [String: Any] in
            let state = i < bad ? ["library_mismatch", "backup_missing"][i % 2] : "verified"
            return [
                "path": String(format: "DCIM/100MSDCF/DSC%05d.ARW", 995 + i), "size": 41_300_000 + i * 90_000,
                "state": state, "detail": "",
                "library": String(format: "/Photos/originals/2026/12/18/20261218_192455_%08x.arw", i * 7919),
            ]
        }
        return [
            "ok": true, "card": card, "files": files, "library_verified": total - bad / 2,
            "backup_verified": card["backup_state"] as? String == "drive_missing" ? 0 : total - bad,
        ]
    case "eject_card", "check_library": return ["ok": true]
    case "library_report":
        guard demoState == "damaged" else { return ["ok": true, "problems": []] }
        return [
            "ok": true,
            "problems": [
                ["path": "/20261118_170414_3fa9c21b.arw", "place": "library", "state": "damaged", "repairable": true],
                ["path": "/20260702_101502_77d0be14.jpg", "place": "backup", "state": "damaged", "repairable": true],
            ],
        ]
    case "pause": return ["ok": true, "paused": true]
    case "resume": return ["ok": true, "paused": false]
    case "ingest_now": return ["ok": true, "imported": 0]
    case "outgest_now": return ["ok": true, "moved": 0]
    default: return ["ok": false, "error": "demo"]
    }
}

// Shows the panel in an ordinary window over a plain backdrop, because a
// menu bar panel closes as soon as anything else is clicked.
@MainActor func showDemoWindow(_ status: FramelogStatus) {
    guard isDemoMode, UserDefaults.standard.bool(forKey: "FramelogDemoWindow") else { return }
    let card = CardInfo(json: demoHistory()[0])
    let page: PanelPage
    switch UserDefaults.standard.string(forKey: "FramelogDemoPage") {
    case "cards": page = .cards(back: .home)
    case "receipt": page = card.map { .receipt($0, back: .home) } ?? .home
    case "settings": page = .settings
    case "types": page = .fileTypes
    case "library": page = .libraryCheck(back: .home)
    default: page = .home
    }
    let window = NSWindow(
        contentRect: NSRect(origin: .zero, size: panelSize), styleMask: [.titled, .closable],
        backing: .buffered, defer: false)
    window.title = "Framelog demo"
    window.isReleasedWhenClosed = false
    window.contentView = NSHostingView(rootView: ContentView(page: page).environmentObject(status))
    window.center()
    window.orderFrontRegardless()
    status.panelOpened(true)
}
#endif
