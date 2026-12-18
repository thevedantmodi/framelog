import XCTest

@testable import menubar

final class RunProgressTests: XCTestCase {
    private let t0 = Date(timeIntervalSince1970: 1_800_000_000)

    private func act(
        _ phase: String, _ done: Int = 0, _ total: Int = 0, volume: String? = nil,
        startedAt: String? = nil
    ) -> ActivityInfo {
        ActivityInfo(
            phase: phase, volume: volume, done: done, total: total, currentFile: nil,
            startedAt: startedAt)
    }

    private func card(id: Int, safe: Bool) -> CardInfo {
        CardInfo(
            id: id, volumeName: "Untitled", finishedAt: "", safeToFormat: safe,
            filesTotal: 1, bytesTotal: 0, filesVerified: 1, filesProblem: 0, filesNew: 1,
            filesExisting: 0, fileTypes: "", cameraModels: "", backupState: "verified",
            problems: [], reportPath: nil)
    }

    // MARK: Parsing

    func testActivityInfo_parsesStartedAt() throws {
        let a = try XCTUnwrap(
            ActivityInfo(json: ["phase": "copying", "started_at": "2026-11-07T10:00:00Z"]))
        XCTAssertEqual(a.startedAt, "2026-11-07T10:00:00Z")
        XCTAssertNil(ActivityInfo(json: ["phase": "idle", "started_at": ""])?.startedAt)
    }

    // MARK: Tracker

    func testTracker_singleIdleGapBetweenPhasesDoesNotEndRun() {
        var tr = RunTracker()
        tr.observe(act("importing", 1, 10), cardID: nil, now: t0)
        XCTAssertNotNil(tr.run)
        tr.observe(act("idle"), cardID: nil, now: t0 + 2)
        XCTAssertNotNil(tr.run, "one idle poll is a gap, not the end")
        XCTAssertTrue(tr.isWindingDown)
        tr.observe(act("backing_up"), cardID: nil, now: t0 + 4)
        XCTAssertEqual(tr.run?.currentPhase, "backing_up")
        XCTAssertEqual(tr.run?.firstPhase, "importing")
        XCTAssertEqual(tr.run?.startedAt, t0)
        XCTAssertFalse(tr.isWindingDown)
        XCTAssertNil(tr.banner(now: t0 + 4))
    }

    func testTracker_sustainedIdleFinishesAndBannerExpires() throws {
        var tr = RunTracker()
        tr.observe(act("copying", 0, 5, volume: "Untitled"), cardID: 3, now: t0)
        tr.observe(act("idle"), cardID: 4, now: t0 + 30)
        tr.observe(act("idle"), cardID: 4, now: t0 + 32)  // 2 s < grace
        XCTAssertNil(tr.banner(now: t0 + 32))
        tr.observe(act("idle"), cardID: 4, now: t0 + 34)
        XCTAssertNil(tr.run)
        let f = try XCTUnwrap(tr.banner(now: t0 + 34))
        XCTAssertEqual(f.elapsed, 30, accuracy: 0.001, "finish time = first idle poll")
        XCTAssertTrue(f.run.isCardRun)
        XCTAssertEqual(f.run.cardIDAtStart, 3)

        tr.observe(act("idle"), cardID: 4, now: t0 + 30 + RunTracker.bannerDuration + 1)
        XCTAssertNil(tr.banner(now: t0 + 30 + RunTracker.bannerDuration + 1))
    }

    func testTracker_resumeSoonAfterFinishMergesRun() {
        var tr = RunTracker()
        tr.observe(act("importing", 1, 2), cardID: nil, now: t0)
        tr.observe(act("idle"), cardID: nil, now: t0 + 10)
        tr.observe(act("idle"), cardID: nil, now: t0 + 14)
        XCTAssertNotNil(tr.banner(now: t0 + 14))
        tr.observe(act("verifying", volume: "Untitled"), cardID: nil, now: t0 + 16)
        XCTAssertEqual(tr.run?.startedAt, t0)
        XCTAssertEqual(tr.run?.firstPhase, "importing")
        XCTAssertNil(tr.banner(now: t0 + 16))
    }

    func testTracker_laterRunStartsFresh() {
        var tr = RunTracker()
        tr.observe(act("importing", 1, 2), cardID: nil, now: t0)
        tr.observe(act("idle"), cardID: nil, now: t0 + 2)
        tr.observe(act("idle"), cardID: nil, now: t0 + 6)
        tr.observe(act("backing_up"), cardID: nil, now: t0 + 50)
        XCTAssertEqual(tr.run?.firstPhase, "backing_up")
        XCTAssertEqual(tr.run?.startedAt, t0 + 50)
    }

    func testTracker_startsFromPhaseStartedAtWhenLaunchedMidRun() {
        var tr = RunTracker()
        tr.observe(
            act("copying", 50, 100, volume: "U", startedAt: "2027-01-15T08:00:00Z"),
            cardID: nil, now: t0)
        XCTAssertEqual(
            tr.run?.startedAt, ISO8601DateFormatter().date(from: "2027-01-15T08:00:00Z"))
    }

    func testTracker_abandonClearsWithoutBanner() {
        var tr = RunTracker()
        tr.observe(act("copying", 1, 5, volume: "U"), cardID: nil, now: t0)
        tr.abandon()
        XCTAssertNil(tr.run)
        XCTAssertNil(tr.banner(now: t0 + 1))
    }

    // MARK: Pipeline

    private func run(first: String, current: String, volume: String? = nil) -> RunState {
        RunState(
            startedAt: t0, firstPhase: first, currentPhase: current, volume: volume,
            cardIDAtStart: nil, lastBusy: act(current))
    }

    func testPipelinePhases_cardRun() {
        let r = run(first: "scanning", current: "importing", volume: "Untitled")
        XCTAssertEqual(
            pipelinePhases(r, backupConfigured: true),
            ["scanning", "copying", "importing", "backing_up", "verifying"])
        XCTAssertEqual(
            pipelinePhases(r, backupConfigured: false),
            ["scanning", "copying", "importing", "verifying"])
    }

    func testPipelinePhases_manualIngestHasNoVerify() {
        let r = run(first: "importing", current: "importing")
        XCTAssertEqual(pipelinePhases(r, backupConfigured: true), ["importing", "backing_up"])
        XCTAssertEqual(pipelinePhases(r, backupConfigured: false), ["importing"])
    }

    func testPipelinePhases_alwaysIncludesCurrent() {
        let r = run(first: "importing", current: "backing_up")
        XCTAssertEqual(pipelinePhases(r, backupConfigured: false), ["importing", "backing_up"])
    }

    func testPipelineLine() {
        let phases = ["scanning", "copying", "importing", "backing_up", "verifying"]
        XCTAssertEqual(
            pipelineLine(phases: phases, current: "importing"),
            "✓ Scan · ✓ Copy · ● Import · ○ Backup · ○ Verify")
        XCTAssertNil(pipelineLine(phases: ["verifying"], current: "verifying"))
        XCTAssertNil(pipelineLine(phases: phases, current: "idle"))
    }

    // MARK: Fractions

    func testPhaseFraction() {
        XCTAssertEqual(phaseFraction(act("copying", 1, 4)), 0.25)
        XCTAssertNil(phaseFraction(act("backing_up", 7, 0)))
        XCTAssertEqual(phaseFraction(act("copying", 9, 4)), 1)
    }

    func testOverallFraction() {
        let phases = ["copying", "importing", "verifying", "backing_up"]
        XCTAssertEqual(overallFraction(phases: phases, current: "importing", phase: 0.5), 0.375)
        XCTAssertEqual(
            overallFraction(phases: phases, current: "backing_up", phase: nil), 0.75,
            "unknown step total still counts the steps before it")
        XCTAssertNil(overallFraction(phases: ["backing_up"], current: "backing_up", phase: nil))
        XCTAssertEqual(overallFraction(phases: ["importing"], current: "importing", phase: 0.2), 0.2)
    }

    func testProgressBarText() {
        XCTAssertEqual(progressBarText(0), "▱▱▱▱▱▱▱▱▱▱▱▱  0%")
        XCTAssertEqual(progressBarText(0.5), "▰▰▰▰▰▰▱▱▱▱▱▱  50%")
        XCTAssertEqual(progressBarText(1.4), "▰▰▰▰▰▰▰▰▰▰▰▰  100%")
    }

    // MARK: Time

    func testDurationString() {
        XCTAssertEqual(durationString(45), "45s")
        XCTAssertEqual(durationString(130), "2m 10s")
        XCTAssertEqual(durationString(3900), "1h 05m")
        XCTAssertEqual(durationString(-3), "0s")
    }

    func testPhaseETA() throws {
        let start = "2027-01-15T08:00:00Z"
        let s = try XCTUnwrap(ISO8601DateFormatter().date(from: start))
        let a = act("copying", 100, 400, startedAt: start)
        XCTAssertEqual(try XCTUnwrap(phaseETA(a, now: s + 60)), 180, accuracy: 0.001)
        XCTAssertNil(phaseETA(a, now: s + 2), "too little history")
        XCTAssertNil(phaseETA(act("copying", 0, 400, startedAt: start), now: s + 60))
        XCTAssertNil(phaseETA(act("backing_up", 5, 0, startedAt: start), now: s + 60))
        XCTAssertNil(phaseETA(act("copying", 100, 400), now: s + 60), "no start time")
    }

    func testTimingLine() {
        XCTAssertEqual(timingLine(elapsed: 130, eta: nil), "2m 10s elapsed")
        XCTAssertEqual(timingLine(elapsed: 130, eta: 30), "2m 10s elapsed · under a minute left")
        XCTAssertEqual(timingLine(elapsed: 130, eta: 150), "2m 10s elapsed · about 3 min left")
        XCTAssertEqual(etaString(3900), "about 1 h 5 min left")
    }

    // MARK: Banner

    func testFinishedBanner() {
        let cardRun = FinishedRun(
            run: RunState(
                startedAt: t0, firstPhase: "scanning", currentPhase: "verifying",
                volume: "Untitled", cardIDAtStart: 3, lastBusy: act("verifying")),
            finishedAt: t0 + 252)
        XCTAssertEqual(
            finishedBannerLine(cardRun, lastCard: card(id: 4, safe: true)),
            "Done in 4m 12s — Untitled is safe to format")
        XCTAssertFalse(finishedNeedsAttention(cardRun, lastCard: card(id: 4, safe: true)))
        XCTAssertEqual(
            finishedBannerLine(cardRun, lastCard: card(id: 4, safe: false)),
            "Done in 4m 12s — don't format Untitled yet")
        XCTAssertTrue(finishedNeedsAttention(cardRun, lastCard: card(id: 4, safe: false)))
        // Same card report as before the run → the run didn't verify anything.
        XCTAssertEqual(finishedBannerLine(cardRun, lastCard: card(id: 3, safe: false)), "Done in 4m 12s")
        XCTAssertFalse(finishedNeedsAttention(cardRun, lastCard: card(id: 3, safe: false)))

        var ingest = cardRun
        ingest.run.volume = nil
        XCTAssertEqual(finishedBannerLine(ingest, lastCard: card(id: 9, safe: false)), "Done in 4m 12s")
    }
}
