import Foundation

// Run-level progress for the menu bar: which pipeline steps a run has been
// through, overall fraction, elapsed time / ETA, and the short "Done" banner
// after it finishes.
//
// The core only reports the *current* phase (PROTOCOL.md §3 "activity") and
// goes briefly idle between phases (each phase defers its own Idle), so the
// run is reconstructed here: a run starts at the first busy poll and only
// ends once the core has stayed idle for `idleGrace`. Everything is pure and
// takes `now` so it can be unit-tested without a core or a clock.

// MARK: - Run state machine

struct RunState: Equatable {
    var startedAt: Date
    var firstPhase: String
    var currentPhase: String
    var volume: String?  // set once any card phase reports one
    var cardIDAtStart: Int?  // last_card id when the run began
    var lastBusy: ActivityInfo

    // A card run (insert → … → verify) names its volume on scan/copy/verify.
    var isCardRun: Bool { volume != nil }
}

struct FinishedRun: Equatable {
    var run: RunState
    var finishedAt: Date

    var elapsed: TimeInterval { max(0, finishedAt.timeIntervalSince(run.startedAt)) }
}

struct RunTracker: Equatable {
    // Longer than one 2 s poll, so a single idle poll between two phases
    // (import → backup, ingest → verify) doesn't end the run.
    static let idleGrace: TimeInterval = 3.5
    // How long the "Done" banner stays in the menu bar and menu.
    static let bannerDuration: TimeInterval = 60
    // A run that resumes this soon after "finishing" was one run with a
    // longer-than-usual gap between phases (e.g. a git push) — merge it back.
    static let resumeWindow: TimeInterval = 15

    private(set) var run: RunState?
    private(set) var finished: FinishedRun?
    private var idleSince: Date?

    // Feed one status poll. `activity` nil = daemon didn't report one.
    mutating func observe(_ activity: ActivityInfo?, cardID: Int?, now: Date) {
        if let a = activity, a.isBusy {
            idleSince = nil
            if run == nil {
                if let f = finished, now.timeIntervalSince(f.finishedAt) <= Self.resumeWindow {
                    run = f.run
                } else {
                    run = RunState(
                        startedAt: a.startedAt.flatMap(parseISO) ?? now,
                        firstPhase: a.phase, currentPhase: a.phase, volume: nil,
                        cardIDAtStart: cardID, lastBusy: a)
                }
                finished = nil
            }
            run?.currentPhase = a.phase
            run?.lastBusy = a
            if let v = a.volume { run?.volume = v }
        } else if let r = run {
            if let since = idleSince {
                if now.timeIntervalSince(since) >= Self.idleGrace {
                    finished = FinishedRun(run: r, finishedAt: since)
                    run = nil
                    idleSince = nil
                }
            } else {
                idleSince = now
            }
        }
        if let f = finished, now.timeIntervalSince(f.finishedAt) > Self.bannerDuration {
            finished = nil
        }
    }

    // Core stopped answering: drop the run without claiming it finished.
    mutating func abandon() {
        run = nil
        idleSince = nil
    }

    // Idle seen but not yet long enough to call the run done — keep the
    // fast poll and keep showing the last progress so the menu doesn't flicker.
    var isWindingDown: Bool { run != nil && idleSince != nil }

    func banner(now: Date) -> FinishedRun? {
        guard let f = finished, now.timeIntervalSince(f.finishedAt) <= Self.bannerDuration
        else { return nil }
        return f
    }
}

private func parseISO(_ s: String) -> Date? { ISO8601DateFormatter().date(from: s) }

// MARK: - Pipeline steps

let pipelineOrder = ["scanning", "copying", "importing", "backing_up", "verifying"]

func pipelineStepName(_ phase: String) -> String {
    switch phase {
    case "scanning": return "Scan"
    case "copying": return "Copy"
    case "importing": return "Import"
    case "backing_up": return "Backup"
    case "verifying": return "Verify"
    default: return phase
    }
}

// The steps this run is expected to go through, from the first phase seen.
// Verify only follows a card run; Backup only runs with a backup configured.
func pipelinePhases(_ run: RunState, backupConfigured: Bool) -> [String] {
    guard let start = pipelineOrder.firstIndex(of: run.firstPhase) else { return [] }
    return pipelineOrder[start...].filter { p in
        if p == run.currentPhase { return true }
        switch p {
        case "verifying": return run.isCardRun
        case "backing_up": return backupConfigured
        default: return true
        }
    }
}

// "✓ Scan · ✓ Copy · ● Import · ○ Backup · ○ Verify"; nil for one-step runs.
func pipelineLine(phases: [String], current: String) -> String? {
    guard phases.count > 1, let idx = phases.firstIndex(of: current) else { return nil }
    return phases.enumerated().map { i, p in
        let mark = i < idx ? "✓" : (i == idx ? "●" : "○")
        return "\(mark) \(pipelineStepName(p))"
    }.joined(separator: " · ")
}

// MARK: - Fractions

// Fraction of the current phase, or nil when its total is unknown.
func phaseFraction(_ a: ActivityInfo) -> Double? {
    guard a.total > 0 else { return nil }
    return min(1, max(0, Double(a.done) / Double(a.total)))
}

// Whole-run fraction: each step weighs the same, so the menu bar bar only
// ever moves forward. nil = indeterminate (one step, unknown total).
func overallFraction(phases: [String], current: String, phase: Double?) -> Double? {
    guard phases.count > 1, let idx = phases.firstIndex(of: current) else { return phase }
    return (Double(idx) + (phase ?? 0)) / Double(phases.count)
}

// "▰▰▰▰▱▱▱▱▱▱▱▱  33%"
func progressBarText(_ fraction: Double, segments: Int = 12) -> String {
    let f = min(1, max(0, fraction))
    let filled = Int((f * Double(segments)).rounded())
    let bar = String(repeating: "▰", count: filled) + String(repeating: "▱", count: segments - filled)
    return "\(bar)  \(Int((f * 100).rounded()))%"
}

// MARK: - Time

// "45s", "2m 10s", "1h 05m".
func durationString(_ seconds: TimeInterval) -> String {
    let s = max(0, Int(seconds.rounded()))
    if s < 60 { return "\(s)s" }
    if s < 3600 { return "\(s / 60)m \(String(format: "%02d", s % 60))s" }
    return "\(s / 3600)h \(String(format: "%02d", (s % 3600) / 60))m"
}

// Seconds left in the current phase at its average rate so far; nil until
// there's enough to go on (a known total, some files done, 5 s of history).
func phaseETA(_ a: ActivityInfo, now: Date) -> TimeInterval? {
    guard a.total > 0, a.done > 0, a.done < a.total,
        let started = a.startedAt.flatMap(parseISO)
    else { return nil }
    let elapsed = now.timeIntervalSince(started)
    guard elapsed >= 5 else { return nil }
    return elapsed * Double(a.total - a.done) / Double(a.done)
}

func etaString(_ seconds: TimeInterval) -> String {
    if seconds < 60 { return "under a minute left" }
    let mins = Int((seconds / 60).rounded(.up))
    if mins < 60 { return "about \(mins) min left" }
    return "about \(mins / 60) h \(mins % 60) min left"
}

// "2m 10s elapsed · about 3 min left"
func timingLine(elapsed: TimeInterval, eta: TimeInterval?) -> String {
    var s = "\(durationString(elapsed)) elapsed"
    if let eta { s += " · \(etaString(eta))" }
    return s
}

// MARK: - Finished banner

// The card verified by this run, if it produced one.
private func cardFromRun(_ f: FinishedRun, lastCard: CardInfo?) -> CardInfo? {
    guard f.run.isCardRun, let c = lastCard, c.id != f.run.cardIDAtStart else { return nil }
    return c
}

func finishedBannerLine(_ f: FinishedRun, lastCard: CardInfo?) -> String {
    let done = "Done in \(durationString(f.elapsed))"
    guard let c = cardFromRun(f, lastCard: lastCard) else { return done }
    return c.safeToFormat
        ? "\(done) — \(c.volumeName) is safe to format"
        : "\(done) — don't format \(c.volumeName) yet"
}

func finishedNeedsAttention(_ f: FinishedRun, lastCard: CardInfo?) -> Bool {
    guard let c = cardFromRun(f, lastCard: lastCard) else { return false }
    return !c.safeToFormat
}
