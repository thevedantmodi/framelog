import AppKit
import Combine
import Darwin
import Foundation
import ServiceManagement
import UniformTypeIdentifiers
import UserNotifications

// MARK: - Pure functions (all testable without live APIs)

// Returns menu item label for the given SMAppService status.
// .requiresApproval shows a visible indicator so the user knows to act.
func loginItemLabelString(status: SMAppService.Status) -> String {
    switch status {
    case .notRegistered: return "Launch at Login"
    case .enabled: return "Launch at Login"
    case .requiresApproval: return "Launch at Login (check System Settings)"
    case .notFound: return "Launch at Login"
    @unknown default: return "Launch at Login"
    }
}

// Returns true when the toggle should appear checked.
func loginItemIsChecked(status: SMAppService.Status) -> Bool {
    switch status {
    case .enabled, .requiresApproval: return true
    default: return false
    }
}

// Returns false only for .notFound — the app bundle isn't recognized, nothing to do.
func loginItemIsInteractive(status: SMAppService.Status) -> Bool {
    if case .notFound = status { return false }
    return true
}

// The notification body after an import.
func importedMessage(_ added: Int) -> String { "Imported \(plural(added, "new photo", "new photos"))" }

// isCoreReachable attempts a POSIX connect() to the Unix socket the Go core
// listens on. Returns immediately — ECONNREFUSED/ENOENT come back in microseconds.
// Pure function; no Swift concurrency needed.
nonisolated func isCoreReachable(socketPath: String) -> Bool {
    let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
    guard fd >= 0 else { return false }
    defer { Darwin.close(fd) }
    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    let pathBytes = socketPath.utf8.prefix(103)  // 104-byte macOS limit
    withUnsafeMutablePointer(to: &addr.sun_path) { ptr in
        pathBytes.withContiguousStorageIfAvailable { src in
            UnsafeMutableRawPointer(ptr).copyMemory(from: src.baseAddress!, byteCount: src.count)
        }
    }
    return withUnsafePointer(to: &addr) { ptr in
        ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
            Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) == 0
        }
    }
}

// Returns a short crash reason parsed from crash.log content, or nil when
// the log is empty/absent. An empty crash.log is the normal case (see
// CLAUDE.md's KeepAlive + CrashLogPath section) — only non-empty content is
// a real signal, so this is what backs the line under
// "Framelog’s core stopped".
func crashReason(logContent: String?) -> String? {
    guard let logContent else { return nil }
    // launchd sends the core's ordinary log here too. Only what comes after
    // the last ordinary line can explain why the core is down now.
    let lines = logContent
        .split(separator: "\n", omittingEmptySubsequences: true)
        .map { $0.trimmingCharacters(in: .whitespaces) }
        .filter { !$0.isEmpty }
    let crash = lines.suffix(while: { !isLogLine($0) })
    // A panic says what happened first; the rest is the trace.
    return crash.first { $0.hasPrefix("panic:") || $0.hasPrefix("fatal error:") } ?? crash.last
}

// "2026-06-22 14:03:11 [INGEST] Done: …" (PROTOCOL.md §7).
private func isLogLine(_ line: String) -> Bool {
    let parts = line.split(separator: " ", maxSplits: 3)
    return parts.count >= 3 && parts[0].count == 10 && parts[1].count == 8
        && parts[2].hasPrefix("[") && parts[2].hasSuffix("]")
}

extension Array {
    // The longest run of elements at the end that all satisfy the predicate.
    fileprivate func suffix(while predicate: (Element) -> Bool) -> ArraySlice<Element> {
        guard let last = lastIndex(where: { !predicate($0) }) else { return self[...] }
        return self[(last + 1)...]
    }
}

// MARK: - Socket client (PROTOCOL.md §3)

// Dials the Unix socket, writes one JSON command line, reads one JSON line
// back, and returns the parsed object. Returns nil on any failure — callers
// treat nil as "core unreachable / no answer" and keep their previous state.
// Send/receive timeouts are set on the socket so a stalled daemon can never
// hang the caller indefinitely (the status handler stats the backup volume,
// which can block on a dead network mount).
nonisolated func sendSocketCommand(
    socketPath: String, payload: String, timeout: TimeInterval = 5, maxBytes: Int = 64 * 1024
) -> [String: Any]? {
    let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
    guard fd >= 0 else { return nil }
    defer { Darwin.close(fd) }

    var tv = timeval(tv_sec: Int(timeout), tv_usec: 0)
    _ = setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
    _ = setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))

    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    let pathBytes = socketPath.utf8.prefix(103)  // 104-byte macOS limit
    withUnsafeMutablePointer(to: &addr.sun_path) { ptr in
        pathBytes.withContiguousStorageIfAvailable { src in
            UnsafeMutableRawPointer(ptr).copyMemory(from: src.baseAddress!, byteCount: src.count)
        }
    }
    let connected = withUnsafePointer(to: &addr) { ptr in
        ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
            Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) == 0
        }
    }
    guard connected else { return nil }

    let line = payload + "\n"
    let wrote = line.withCString { Darwin.write(fd, $0, strlen($0)) }
    guard wrote > 0 else { return nil }

    // Read until newline or EOF — the response is one JSON line, which can
    // exceed a single read.
    var data = Data()
    var buf = [UInt8](repeating: 0, count: 16 * 1024)
    while data.count < maxBytes {
        let n = Darwin.read(fd, &buf, buf.count)
        guard n > 0 else { break }
        data.append(contentsOf: buf[0..<n])
        if buf[0..<n].contains(0x0A) { break }
    }
    guard !data.isEmpty else { return nil }
    return (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
}

// Sends {"command":"status"} and returns the full response object, or nil if
// the core is unreachable.
nonisolated func fetchStatus(socketPath: String) -> [String: Any]? {
    sendSocketCommand(socketPath: socketPath, payload: "{\"command\":\"status\"}")
}

// Every command the panel sends goes through here, so demo mode can answer
// without touching the real core.
nonisolated func askCore(_ payload: String, timeout: TimeInterval = 5, maxBytes: Int = 64 * 1024)
    -> [String: Any]?
{
    #if DEBUG
        if isDemoMode { return demoReply(payload) }
    #endif
    return sendSocketCommand(
        socketPath: FramelogPaths.socket.path, payload: payload, timeout: timeout, maxBytes: maxBytes)
}

// Sends {"command":"pause"} or {"command":"resume"} and returns the
// acknowledged "paused" field, or nil if the socket is unreachable / the
// daemon predates this command (caller should not assume the toggle took
// effect and should re-poll).
nonisolated func sendPauseResume(pause: Bool) -> Bool? {
    let payload = "{\"command\":\"\(pause ? "pause" : "resume")\"}"
    guard let json = askCore(payload),
        json["ok"] as? Bool == true
    else { return nil }
    return json["paused"] as? Bool
}

// Sends set_backup_path. Fire-and-forget — failures are silent (the drive
// picker already confirmed a valid path); the next status poll shows the result.
nonisolated func sendSetBackupPath(_ path: String) {
    // Escape path for JSON (backslashes and quotes are the only chars that need it
    // on macOS volume paths, but a full escape is safer).
    let escaped =
        path
        .replacingOccurrences(of: "\\", with: "\\\\")
        .replacingOccurrences(of: "\"", with: "\\\"")
    _ = askCore("{\"command\":\"set_backup_path\",\"path\":\"\(escaped)\"}")
}

// MARK: - Degraded-capability display (PROTOCOL.md §3 capabilities)

// Returns warnings for missing optional binaries other than rclone (which
// gets the backup row). Pure function; unknown or
// absent keys produce no warning so older daemons stay quiet.
func capabilityWarnings(_ caps: [String: Any]?) -> [String] {
    guard let caps else { return [] }
    var warnings: [String] = []
    if caps["sd_card_watch"] as? Bool == false {
        warnings.append("SD card detection off — diskutil missing")
    }
    if caps["ac_power_gate"] as? Bool == false {
        warnings.append("AC-power check off — pmset missing")
    }
    if caps["lightroom_check"] as? Bool == false {
        warnings.append("Lightroom check off — pgrep missing")
    }
    return warnings
}

enum CoreInstallState {
    case idle, installing, success
    case error(String)

    var label: String {
        switch self {
        case .idle: return "Reinstall core"
        case .installing: return "Installing…"
        case .success: return "Installed"
        // Stays until the next attempt: an auto-install that fails leaves no
        // daemon running, so it must not vanish before anyone sees it.
        case .error: return "Install failed, try again"
        }
    }
    var isInProgress: Bool {
        if case .installing = self { return true }
        return false
    }
}

enum CoreRestartState {
    case idle, restarting, success
    case error(String)

    var label: String {
        switch self {
        case .idle: return "Restart core"
        case .restarting: return "Restarting…"
        case .success: return "Restarted"
        case .error: return "Restart failed"
        }
    }
    var isInProgress: Bool {
        if case .restarting = self { return true }
        return false
    }
}

// Poll cadence (PROTOCOL.md §5): 15 s when idle — don't change that number —
// and 2 s while the core is working or the panel is open.
func pollInterval(busy: Bool, panelOpen: Bool) -> TimeInterval { busy || panelOpen ? 2 : 15 }

// Work the panel can start; the raw value is the socket command.
enum CoreJob: String {
    case ingest = "ingest_now"
    case outgest = "outgest_now"
    case verify = "verify_card"
    case backup = "backup_now"

    func message(_ json: [String: Any]?) -> String {
        switch self {
        case .ingest: return ingestNowMessage(json)
        case .outgest: return outgestNowMessage(json)
        case .verify: return verifyResultMessage(json)
        case .backup: return backupNowMessage(json)
        }
    }
}

// MARK: - FramelogStatus

@MainActor
final class FramelogStatus: ObservableObject {
    // Everything the main screen shows (PanelState.swift).
    @Published var panel = PanelInput()
    @Published private(set) var loginItemStatus: SMAppService.Status = .notRegistered
    @Published private(set) var runningJobs: Set<CoreJob> = []
    @Published private(set) var coreInstallState: CoreInstallState = .idle
    @Published private(set) var coreRestartState: CoreRestartState = .idle
    @Published private(set) var pauseToggleInFlight = false
    // One line of feedback for the last thing the user did; clears itself.
    @Published private(set) var note: String?
    private var noteID = 0
    @Published private(set) var menuBarBadge: MenuBarBadge = .none
    // The last few card checks (card_history), newest first.
    @Published private(set) var cardHistory: [CardInfo] = []
    private var historyCardID: Int?
    // Receipts by report id, loaded when first needed.
    @Published private(set) var receipts: [Int: ReceiptInfo] = [:]
    @Published private(set) var receiptsUnavailable: Set<Int> = []
    private var receiptsLoading: Set<Int> = []
    // Things wrong with the setup, listed in Settings.
    @Published private(set) var warnings: [String] = []
    // Every known file type (on or off) plus custom ones, from status.
    @Published private(set) var fileTypes: [FileTypeInfo] = []
    private var isBusy = false
    private var isPanelOpen = false
    private var volumeChanges: Set<AnyCancellable> = []
    private var isRefreshing = false
    private var refreshAgain = false

    private var library = LibraryCount()
    // Photos are being chosen for or moved to the Trash (Removal.swift).
    @Published var isRemoving = false
    @Published private(set) var isEjecting = false
    // "Upload to Photo Maps" (Upload.swift). Kept here so a run survives leaving its page.
    let uploads = UploadModel()
    // The library check's last findings (LibraryCheck.swift).
    @Published var libraryProblems: [LibraryProblem] = []
    @Published var isRepairing = false
    private var lastSeenDamaged: Int?
    private var timer: Timer?
    private var timerInterval: TimeInterval = 0
    // Same rule as LibraryCount: the card report and backup
    // run already on disk at launch are not news.
    private var hasSeededReports = false
    private var lastSeenCardID: Int?
    private var lastSeenBackupRunAt: String?
    private var lastSeenPreviewKey: String?
    private var lastSeenCatalogError = ""
    private var runTracker = RunTracker()

    // Version stamped into the app bundle at build time — same source as framelogd's
    // -ldflags Version. Used to detect when an upgrade replaced the bundle but the
    // old daemon is still running.
    let bundledVersion: String? =
        Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String
    // Guard against re-triggering install in the same app session.
    private var hasAutoInstalled = false

    init() {
        NotificationClicks.shared.install()
        requestNotificationPermissionIfNeeded()
        refreshLoginItemStatus()
        scheduleTimer(busy: false)
        watchVolumes()
        refresh()  // may switch to the fast cadence if the core is busy
        #if DEBUG
            Task { showDemoWindow(self) }
        #endif
    }

    // Notifications only fire on transitions, so the faster cadence can't
    // spam them.
    private func scheduleTimer(busy: Bool) {
        isBusy = busy
        let interval = pollInterval(busy: busy, panelOpen: isPanelOpen)
        guard interval != timerInterval else { return }
        timerInterval = interval
        timer?.invalidate()
        timer = Timer.scheduledTimer(withTimeInterval: interval, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated { self?.refresh() }
        }
    }

    // The panel opened or closed: poll faster while someone is looking.
    func panelOpened(_ open: Bool) {
        isPanelOpen = open
        scheduleTimer(busy: isBusy)
        if open { refresh() }
    }

    // A drive or card was connected or removed: don't wait for the next poll.
    private func watchVolumes() {
        let center = NSWorkspace.shared.notificationCenter
        for name in [NSWorkspace.didMountNotification, NSWorkspace.didUnmountNotification] {
            center.publisher(for: name)
                .sink { [weak self] _ in self?.refresh() }
                .store(in: &volumeChanges)
        }
        // macOS won't eject a drive with an open file on it, so a library check
        // reading the drive has to let go first.
        center.publisher(for: NSWorkspace.willUnmountNotification)
            .sink { [weak self] note in
                guard let self, let check = panel.libraryCheck, check.running, check.place == "backup",
                    let volume = note.userInfo?[NSWorkspace.volumeURLUserInfoKey] as? URL,
                    ((panel.backup?.path ?? "") + "/").hasPrefix(volume.path + "/")
                else { return }
                _ = askCore("{\"command\":\"check_library\",\"stop\":true}", timeout: 1)
                Thread.sleep(forTimeInterval: 0.2)
            }
            .store(in: &volumeChanges)
    }

    deinit { timer?.invalidate() }

    // MARK: Login item (FL-402)

    func refreshLoginItemStatus() {
        loginItemStatus = SMAppService.mainApp.status
    }

    func toggleLoginItem() {
        switch loginItemStatus {
        case .notRegistered:
            try? SMAppService.mainApp.register()
        case .enabled:
            try? SMAppService.mainApp.unregister()
        case .requiresApproval:
            // Already registered, pending approval — direct user to System Settings.
            SMAppService.openSystemSettingsLoginItems()
        case .notFound:
            // Bundle not recognized; nothing the app can do. Disabled in UI.
            break
        @unknown default:
            break
        }
        refreshLoginItemStatus()
    }

    // MARK: Refresh cycle (FL-403, FL-405)

    // Reads the catalog and asks the core for its status off the main thread,
    // so a slow answer never freezes the panel, then applies the result.
    // One poll at a time; a request during a poll runs another after it.
    func refresh() {
        guard !isRefreshing else {
            refreshAgain = true
            return
        }
        isRefreshing = true
        let db = FramelogPaths.catalogDB.path
        let socket = FramelogPaths.socket.path
        let crashLog = FramelogPaths.crashLog
        Task.detached {
            #if DEBUG
                let snapshot = isDemoMode ? demoSnapshot() : CatalogReader.read(dbPath: db)
                let polled = isDemoMode ? demoStatus() : fetchStatus(socketPath: socket)
                let reachable = isDemoMode ? polled != nil : isCoreReachable(socketPath: socket)
            #else
                let snapshot = CatalogReader.read(dbPath: db)
                let polled = fetchStatus(socketPath: socket)
                let reachable = isCoreReachable(socketPath: socket)
            #endif
            // Read fresh each poll while the core is down, so an old crash's
            // reason doesn't linger once fixed.
            let crash = reachable ? nil : try? String(contentsOf: crashLog, encoding: .utf8)
            await MainActor.run {
                self.apply(snapshot: snapshot, reachable: reachable, polled: polled, crashLog: crash)
                self.isRefreshing = false
                if self.refreshAgain {
                    self.refreshAgain = false
                    self.refresh()
                }
            }
        }
    }

    private func apply(
        snapshot: CatalogSnapshot?, reachable: Bool, polled: [String: Any]?, crashLog: String?
    ) {
        // Reuse this tick for import notifications (FL-405) — no second timer.
        if let added = library.update(status: polled, snapshot: snapshot) {
            postNotification(title: "Framelog", body: importedMessage(added))
        }

        panel.hasPolled = true
        panel.coreReachable = reachable
        panel.hasCatalog = snapshot != nil
        panel.photoCount = library.photoCount
        panel.lastImport = library.lastImport
        panel.crashReason = crashReason(logContent: crashLog)
        refreshLoginItemStatus()
        checkForUpdate()

        // One status round-trip supplies everything else. No answer → keep
        // the previous values, but not a frozen progress ring, and don't
        // claim the run finished.
        guard let status = polled else {
            runTracker.abandon()
            updateRunDisplay(activity: nil)
            scheduleTimer(busy: false)
            return
        }

        if let paused = status["paused"] as? Bool, !pauseToggleInFlight { panel.isPaused = paused }
        panel.backupConfigured = status["backup_configured"] as? Bool ?? false
        panel.uploadConfigured = (status["upload"] as? [String: Any])?["configured"] as? Bool ?? false
        panel.backupMounted = status["backup_drive_mounted"] as? Bool ?? false
        let caps = status["capabilities"] as? [String: Any]
        panel.rcloneMissing = caps?["backup"] as? Bool == false
        applyReports(
            activity: ActivityInfo(json: status["activity"] as? [String: Any]),
            backup: BackupInfo(json: status["backup"] as? [String: Any]),
            card: CardInfo(json: status["last_card"] as? [String: Any]),
            preview: PreviewInfo(json: status["card_preview"] as? [String: Any]))
        let check = LibraryCheckInfo(json: status["library_check"] as? [String: Any])
        panel.libraryCheck = check
        if let check {
            if let seen = lastSeenDamaged, check.damaged > seen {
                postNotification(title: "\(damagedText(check.damaged)) found", body: damagedSubtitle(check))
            }
            lastSeenDamaged = check.damaged
        }
        warnings =
            [
                panel.backup.flatMap { backupProblemLine($0, configured: panel.backupConfigured) },
                panel.backup.flatMap { catalogProblemLine($0, configured: panel.backupConfigured) },
            ]
            .compactMap { $0 } + capabilityWarnings(caps)
        if status["file_types"] != nil {
            fileTypes = FileTypeInfo.list(json: status["file_types"])
        }

        if !hasAutoInstalled, let expected = bundledVersion,
            let running = status["daemon_version"] as? String,
            !running.isEmpty, running != expected
        {
            hasAutoInstalled = true
            installCore()
        }
    }

    // MARK: Run progress

    private func updateRunDisplay(activity: ActivityInfo?) {
        // While winding down between phases, keep the last busy snapshot on
        // screen instead of flickering to idle for one poll.
        let shown: ActivityInfo? =
            (activity?.isBusy ?? false) ? activity : runTracker.run?.lastBusy
        panel.activity = shown
        if let a = shown, let run = runTracker.run {
            panel.phases = pipelinePhases(run, backupConfigured: panel.backupConfigured)
            panel.overall = overallFraction(
                phases: panel.phases, current: a.phase, phase: phaseFraction(a))
            menuBarBadge = .progress(panel.overall)
            return
        }
        panel.phases = []
        panel.overall = nil
        if panel.isPaused {
            menuBarBadge = .paused
        } else if let f = runTracker.banner(now: Date()) {
            menuBarBadge = finishedNeedsAttention(f, lastCard: panel.lastCard) ? .attention : .done
        } else {
            menuBarBadge = .none
        }
    }

    // MARK: Card + backup reporting

    private func applyReports(
        activity: ActivityInfo?, backup: BackupInfo?, card: CardInfo?, preview: PreviewInfo?
    ) {
        panel.backup = backup
        panel.lastCard = card
        panel.preview = preview
        runTracker.observe(activity, cardID: card?.id, now: Date())
        updateRunDisplay(activity: activity)
        scheduleTimer(busy: (activity?.isBusy ?? false) || runTracker.isWindingDown)
        if let id = card?.id {
            panel.receipt = receipts[id]
            loadReceipt(id)
        }
        refreshCardHistory(latestID: card?.id)
        let previewKey = preview.map { "\($0.volumeName)|\($0.checkedAt)" }

        // Notify on transitions only, never for what was already on disk.
        if hasSeededReports {
            if let preview, let previewKey, previewKey != lastSeenPreviewKey {
                let n = previewNotification(preview)
                postNotification(title: n.title, body: n.body)
            }
            if let card, card.id != lastSeenCardID {
                let n = cardNotification(card)
                postNotification(title: n.title, body: n.body, openPath: card.reportPath)
            }
            if let backup, !backup.lastRunAt.isEmpty, backup.lastRunAt != lastSeenBackupRunAt,
                let n = backupFailureNotification(backup)
            {
                postNotification(title: n.title, body: n.body)
            }
            if let backup,
                let n = catalogFailureNotification(backup, previousError: lastSeenCatalogError)
            {
                postNotification(title: n.title, body: n.body)
            }
        }
        hasSeededReports = true
        lastSeenCatalogError = backup?.catalogError ?? lastSeenCatalogError
        lastSeenCardID = card?.id ?? lastSeenCardID
        lastSeenBackupRunAt = backup?.lastRunAt ?? lastSeenBackupRunAt
        lastSeenPreviewKey = previewKey ?? lastSeenPreviewKey
    }

    // MARK: File types (set_import_types)

    func toggleFileType(_ ext: String) {
        guard let types = importTypesAfterToggling(fileTypes, ext: ext) else {
            say("At least one file type must stay on")
            return
        }
        sendImportTypes(types)
    }

    func addFileType() {
        let alert = NSAlert()
        alert.messageText = "Add File Type"
        alert.informativeText =
            "Framelog will import files with this extension from your cards, e.g. INSV or BRAW."
        alert.addButton(withTitle: "Add")
        alert.addButton(withTitle: "Cancel")
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 200, height: 24))
        field.placeholderString = "Extension"
        alert.accessoryView = field
        NSApp.activate()
        guard alert.runModal() == .alertFirstButtonReturn else { return }
        guard let types = importTypesAdding(fileTypes, typed: field.stringValue) else {
            say("Use letters and numbers only, like INSV")
            return
        }
        sendImportTypes(types)
    }

    func resetFileTypes() { sendImportTypes(nil) }

    private func sendImportTypes(_ types: [String]?) {
        let payload = importTypesPayload(types)
        Task.detached {
            let json = askCore(payload)
            await MainActor.run {
                self.say(setImportTypesMessage(json))
                if json?["ok"] as? Bool == true {
                    self.fileTypes = FileTypeInfo.list(json: json?["file_types"])
                }
            }
        }
    }

    // MARK: Actions on the core (FL-404)

    func isRunning(_ job: CoreJob) -> Bool { runningJobs.contains(job) }

    // Import from inbox/, file exports, verify the mounted card, or back up.
    // The core replies when the work ends, which can take as long as reading
    // a whole card, so no 5 s socket timeout here.
    func run(_ job: CoreJob, then: (@MainActor (FramelogStatus) -> Void)? = nil) {
        guard !isRunning(job) else { return }
        runningJobs.insert(job)
        say(nil)
        // Pick up the live progress soon, not at the next 15 s poll.
        Task {
            try? await Task.sleep(for: .seconds(0.5))
            refresh()
        }
        let payload = "{\"command\":\"\(job.rawValue)\"}"
        Task.detached {
            let json = askCore(payload, timeout: 4 * 3600)
            await MainActor.run {
                self.runningJobs.remove(job)
                self.say(job.message(json))
                self.refresh()
                if json?["ok"] as? Bool == true { then?(self) }
            }
        }
    }

    // Backs up, then checks the card again if it's still in the reader: a
    // finished backup alone doesn't turn "don't format" into "safe".
    func retryBackup() {
        let recheck = panel.lastCardIsMounted && panel.lastCard?.safeToFormat == false
        run(.backup) { status in
            if recheck, status.panel.backupMounted { status.run(.verify) }
        }
    }

    // Shows one line of feedback in the panel for a while; nil clears it.
    func say(_ message: String?) {
        note = message
        noteID += 1
        let id = noteID
        guard message != nil else { return }
        Task {
            try? await Task.sleep(for: .seconds(30))
            if id == noteID { note = nil }
        }
    }

    func perform(_ action: HeroAction) {
        switch action {
        case .installCore: installCore()
        case .restartCore: restartCore()
        case .resume: togglePause()
        case .retryBackup: retryBackup()
        case .checkCard: run(.verify)
        case .ejectCard: ejectCard()
        case .openReceipt, .openLibraryCheck: break  // navigation, handled by the panel
        }
    }

    func ejectCard() {
        guard !isEjecting, let volume = panel.lastCard?.volumeName,
            let data = try? JSONSerialization.data(withJSONObject: ["command": "eject_card", "volume": volume]),
            let payload = String(data: data, encoding: .utf8)
        else { return }
        isEjecting = true
        Task.detached {
            let json = askCore(payload, timeout: 60)
            await MainActor.run {
                self.isEjecting = false
                self.say(ejectMessage(json, volume: volume))
                self.refresh()
            }
        }
    }

    // MARK: Receipts

    // Loads a report's file list once; the panel shows it as the receipt.
    func loadReceipt(_ id: Int) {
        guard receipts[id] == nil, !receiptsUnavailable.contains(id),
            receiptsLoading.insert(id).inserted
        else { return }
        Task.detached {
            // About 200 bytes per file; 64 MB is far beyond any real card.
            let json = askCore(
                "{\"command\":\"card_report\",\"id\":\(id)}", timeout: 15, maxBytes: 64 << 20)
            let receipt = ReceiptInfo(json: json)
            await MainActor.run {
                self.receiptsLoading.remove(id)
                if let receipt {
                    self.receipts[id] = receipt
                    if self.panel.lastCard?.id == id { self.panel.receipt = receipt }
                } else if json != nil {
                    // Answered, but no list: an older core, or the report is gone.
                    self.receiptsUnavailable.insert(id)
                }
            }
        }
    }

    // Copies the plain-text receipt wherever the user picks.
    func saveReceiptCopy(_ card: CardInfo) {
        guard let path = card.reportPath, FileManager.default.fileExists(atPath: path) else {
            say("The receipt file is gone")
            return
        }
        let source = URL(fileURLWithPath: path)
        let save = NSSavePanel()
        save.nameFieldStringValue = source.lastPathComponent
        save.allowedContentTypes = [.plainText]
        NSApp.activate()
        guard save.runModal() == .OK, let target = save.url, target != source else { return }
        do {
            // The save panel already asked before replacing a file.
            try Data(contentsOf: source).write(to: target, options: .atomic)
            say("Receipt saved")
        } catch {
            say("Couldn’t save the receipt: \(error.localizedDescription)")
        }
    }

    func openReport(_ path: String) {
        NSWorkspace.shared.open(URL(fileURLWithPath: path))
    }

    // Re-fetches card_history only when a new card report appears (or on
    // the first poll), not on every status poll.
    private func refreshCardHistory(latestID: Int?) {
        guard let latestID, latestID != historyCardID else { return }
        Task.detached {
            let json = askCore("{\"command\":\"card_history\"}")
            let cards = CardInfo.history(json: json)
            await MainActor.run {
                guard json != nil else { return }  // unreachable: retry next poll
                self.cardHistory = cards
                self.historyCardID = latestID
            }
        }
    }

    func openReportsFolder() {
        try? FileManager.default.createDirectory(
            at: FramelogPaths.reportsDir, withIntermediateDirectories: true)
        NSWorkspace.shared.open(FramelogPaths.reportsDir)
    }

    func openBackupFolder() {
        let path = panel.backup?.path ?? ""
        guard let folder = backupFolder(path: path, exists: { FileManager.default.fileExists(atPath: $0) })
        else { return say("Can’t find the backup folder") }
        NSWorkspace.shared.open(URL(fileURLWithPath: folder, isDirectory: true))
    }

    // MARK: Notifications (FL-405)

    private func requestNotificationPermissionIfNeeded() {
        #if DEBUG
            if isDemoMode { return }
        #endif
        let key = "notificationPermissionRequested"
        guard !UserDefaults.standard.bool(forKey: key) else { return }
        UserDefaults.standard.set(true, forKey: key)
        Task {
            try? await UNUserNotificationCenter.current()
                .requestAuthorization(options: [.alert, .sound])
        }
    }

    private func postNotification(title: String, body: String, openPath: String? = nil) {
        #if DEBUG
            if isDemoMode { return }  // demo cards are fake — don't notify
        #endif
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        if let openPath { content.userInfo = [NotificationClicks.openPathKey: openPath] }
        let req = UNNotificationRequest(
            identifier: UUID().uuidString, content: content, trigger: nil)
        Task { try? await UNUserNotificationCenter.current().add(req) }
    }

    // MARK: Pause / resume

    // Toggles the daemon's global pause state. Optimistic UI: flips isPaused
    // immediately so the panel updates without waiting on the socket
    // round-trip, then reconciles with the daemon's actual acknowledged state
    // (or the next 15s status poll, if this request fails silently).
    func togglePause() {
        guard !pauseToggleInFlight else { return }
        let target = !panel.isPaused
        pauseToggleInFlight = true
        panel.isPaused = target
        Task.detached {
            let acked = sendPauseResume(pause: target)
            await MainActor.run {
                self.panel.isPaused = acked ?? !target
                if acked == nil { self.say("Core didn’t respond") }
                self.pauseToggleInFlight = false
                self.refresh()
            }
        }
    }

    // MARK: Core install (FL-603)

    private static let gitRemoteURLKey = "gitRemoteURL"

    func installCore() {
        guard !coreInstallState.isInProgress else { return }
        guard let binary = FramelogPaths.framelogdBinary else {
            coreInstallState = .error("framelogd not found")
            say("Install failed: framelogd isn’t in the app")
            return
        }
        coreInstallState = .installing
        var arguments = ["install"]
        let remoteURL = UserDefaults.standard.string(forKey: Self.gitRemoteURLKey) ?? ""
        if !remoteURL.isEmpty {
            arguments += ["--remote", remoteURL]
        }
        Task.detached {
            let proc = Process()
            proc.executableURL = binary
            proc.arguments = arguments
            do {
                try proc.run()
                proc.waitUntilExit()
                let ok = proc.terminationStatus == 0
                await MainActor.run {
                    self.coreInstallState = ok ? .success : .error("exit \(proc.terminationStatus)")
                    self.say(ok ? nil : "Install failed (exit \(proc.terminationStatus))")
                    if ok { self.resetInstallState() }
                    self.refresh()
                }
            } catch {
                await MainActor.run {
                    self.coreInstallState = .error(error.localizedDescription)
                    self.say("Install failed: \(error.localizedDescription)")
                }
            }
        }
    }

    private func resetInstallState() {
        Task {
            try? await Task.sleep(for: .seconds(3))
            coreInstallState = .idle
        }
    }

    // MARK: Core restart

    // Restarts the daemon via `launchctl kickstart -k`, which kills and
    // relaunches the existing launchd job without touching the plist —
    // cheaper than installCore()'s bootout+bootstrap+rewrite when the job is
    // already correctly registered and just needs a kick (e.g. it's hung or
    // the operator wants a clean restart after changing config on disk).
    func restartCore() {
        guard !coreRestartState.isInProgress else { return }
        coreRestartState = .restarting
        let uid = Darwin.getuid()
        // Must match launchd.Label in the Go core (core/launchd/launchd.go).
        // Captured as a local instead of a static let so it's a plain
        // non-isolated value the detached Task can read without hopping
        // back to the main actor.
        let label = "com.framelog.core"
        Task.detached {
            let proc = Process()
            proc.executableURL = URL(fileURLWithPath: "/bin/launchctl")
            proc.arguments = ["kickstart", "-k", "gui/\(uid)/\(label)"]
            let stderrPipe = Pipe()
            proc.standardError = stderrPipe
            do {
                try proc.run()
                proc.waitUntilExit()
                let ok = proc.terminationStatus == 0
                await MainActor.run {
                    if ok {
                        self.coreRestartState = .success
                    } else {
                        let errData = stderrPipe.fileHandleForReading.readDataToEndOfFile()
                        let errText = String(data: errData, encoding: .utf8)?
                            .trimmingCharacters(in: .whitespacesAndNewlines)
                        self.coreRestartState = .error(
                            (errText?.isEmpty == false ? errText : nil)
                                ?? "exit \(proc.terminationStatus)")
                        self.say("Couldn’t restart it. Try Settings, then Reinstall core")
                    }
                    self.resetRestartState()
                }
            } catch {
                await MainActor.run {
                    self.coreRestartState = .error(error.localizedDescription)
                    self.resetRestartState()
                }
            }
        }
    }

    private func resetRestartState() {
        Task {
            try? await Task.sleep(for: .seconds(3))
            coreRestartState = .idle
            refresh()
        }
    }

    // MARK: Backup path (set_backup_path IPC command)

    func chooseAndSetBackupDrive() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.allowsMultipleSelection = false
        panel.prompt = "Set as Backup Drive"
        panel.message = "Choose the folder where Framelog should copy your originals."
        NSApp.activate()
        guard panel.runModal() == .OK, let url = panel.url else { return }
        Task.detached {
            sendSetBackupPath(url.path)
            await MainActor.run { self.refresh() }
        }
    }

    func configureGitRemote() {
        let alert = NSAlert()
        alert.messageText = "Git Remote URL"
        alert.informativeText =
            "Where framelogd pushes originals/ to (e.g. git@github.com:user/photos.git). Leave blank to unset."
        alert.addButton(withTitle: "Save")
        alert.addButton(withTitle: "Cancel")
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 280, height: 24))
        field.stringValue = UserDefaults.standard.string(forKey: Self.gitRemoteURLKey) ?? ""
        alert.accessoryView = field
        NSApp.activate()
        guard alert.runModal() == .alertFirstButtonReturn else { return }
        let url = field.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        UserDefaults.standard.set(url, forKey: Self.gitRemoteURLKey)
        objectWillChange.send()
        guard !url.isEmpty else { return }
        installCore()
    }

    // MARK: Other menu actions (FL-406)

    func openLogFile() {
        NSWorkspace.shared.open(FramelogPaths.framelogLog)
    }

    func runSetup() {
        // Re-runs login-item registration and notification permission request.
        // Scope: only what this app owns (login item + notification permission).
        // Does NOT install or touch the Go core's launchd agent (com.framelog.core.plist) —
        // that is FL-303's job, deliberately separate from the frontend's setup flow.
        try? SMAppService.mainApp.register()
        refreshLoginItemStatus()
        Task {
            try? await UNUserNotificationCenter.current()
                .requestAuthorization(options: [.alert, .sound])
        }
    }

    // MARK: View bindings
    var hasGitRemote: Bool {
        !(UserDefaults.standard.string(forKey: Self.gitRemoteURLKey) ?? "").isEmpty
    }
    var versionString: String {
        if let version = bundledVersion {
            return "Framelog \(version)"
        }
        return "Framelog"
    }

    var loginItemLabel: String { loginItemLabelString(status: loginItemStatus) }
    var loginItemIsOn: Bool { loginItemIsChecked(status: loginItemStatus) }
    var loginItemIsEnabled: Bool { loginItemIsInteractive(status: loginItemStatus) }
}
