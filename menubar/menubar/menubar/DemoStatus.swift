#if DEBUG
import Foundation

// Debug-only demo: launch with `-FramelogDemo YES` and the app shows a
// scripted card run (scan → copy → import → backup → verify, with an idle
// gap between phases like the real core) instead of polling the socket.
// Lets you see the menu bar progress UI without inserting a card or
// touching the running daemon. Not compiled into Release builds.

let isDemoMode = UserDefaults.standard.bool(forKey: "FramelogDemo")

private let demoEpoch = Date()
private let demoCycle: TimeInterval = 150  // run ≈ 62 s, then idle (banner)

// (phase, start, end, total) — total 0 = unknown, "idle" = gap.
private let demoTimeline: [(String, TimeInterval, TimeInterval, Int)] = [
    ("scanning", 0, 4, 0),
    ("copying", 4, 24, 120),
    ("idle", 24, 26, 0),
    ("importing", 26, 40, 120),
    ("idle", 40, 41, 0),
    ("backing_up", 41, 50, 0),
    ("idle", 50, 51, 0),
    ("verifying", 51, 63, 240),
]

func demoStatus(now: Date = Date()) -> [String: Any] {
    let t = now.timeIntervalSince(demoEpoch)
    let cycle = Int(t / demoCycle)
    let into = t.truncatingRemainder(dividingBy: demoCycle)
    let iso = ISO8601DateFormatter()

    var activity: [String: Any] = ["phase": "idle", "done": 0, "total": 0]
    if let (phase, start, end, total) = demoTimeline.first(where: { into >= $0.1 && into < $0.2 }),
        phase != "idle"
    {
        let frac = (into - start) / (end - start)
        let done = total > 0 ? Int(frac * Double(total)) : Int(frac * 60)
        activity = [
            "phase": phase, "done": done, "total": total,
            "current_file": String(format: "DSC%05d.ARW", 1000 + done),
            "started_at": iso.string(from: demoEpoch + Double(cycle) * demoCycle + start),
        ]
        if ["scanning", "copying", "verifying"].contains(phase) { activity["volume"] = "Untitled" }
    }

    // A new card report lands when verification ends; alternate safe / not
    // safe each cycle so both the ✓ and ⚠ banners show up.
    let verified = into >= demoTimeline.last!.2
    let cardID = 1 + cycle * 2 + (verified ? 1 : 0)
    let safe = cardID % 4 != 0
    let card: [String: Any] = [
        "id": cardID, "volume_name": "Untitled", "safe_to_format": safe,
        "files_total": 120, "files_verified": safe ? 120 : 118, "files_problem": safe ? 0 : 2,
        "files_new": 120, "backup_state": safe ? "verified" : "incomplete",
        "problems": safe ? [] : ["2 files are not on the backup drive yet"],
    ]

    return [
        "paused": false, "backup_configured": true, "backup_drive_mounted": true,
        "capabilities": ["backup": true],
        "activity": activity, "last_card": card,
    ]
}
#endif
