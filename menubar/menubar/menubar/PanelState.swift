import Foundation

// What the panel's main screen says, worked out from the core's status.
// Pure: FramelogStatus fills in a PanelInput, the views draw the result.

// MARK: - Input

struct PanelInput {
    var hasPolled = false
    var coreReachable = false
    var hasCatalog = false
    var crashReason: String?
    var isPaused = false
    var photoCount = 0
    var lastImport: String?

    // The run in progress, held through the short idle gaps between phases.
    var activity: ActivityInfo?
    var phases: [String] = []
    var overall: Double?  // nil while busy = unknown length

    var preview: PreviewInfo?  // set while a card is mounted
    var lastCard: CardInfo?
    var receipt: ReceiptInfo?  // last card's, once loaded

    var backup: BackupInfo?
    var backupConfigured = false
    var backupMounted = false
    var rcloneMissing = false
    var uploadConfigured = false  // a Photo Maps site and token are saved

    var libraryCheck: LibraryCheckInfo?  // nil with an older core
    var updateVersion: String?  // a newer Framelog, when there is one

    var driveName: String { backupDriveName(path: backup?.path ?? "") }

    // The last checked card is still in the reader.
    var lastCardIsMounted: Bool {
        guard let preview, let lastCard else { return false }
        return preview.volumeName == lastCard.volumeName
            && !shouldShowPreview(preview, lastCard: lastCard)
    }
}

// "/Volumes/Nate/Photos" → "Nate"; any other folder → its own name.
func backupDriveName(path: String) -> String {
    let parts = path.split(separator: "/").map(String.init)
    if parts.count >= 2, parts[0] == "Volumes" { return parts[1] }
    return parts.last ?? "Backup drive"
}

// MARK: - Dial and headline

enum HeroKind: Equatable {
    case connecting, notInstalled, stopped, paused, ready, found, working, safe, attention
}

enum HeroAction: Equatable {
    case installCore, restartCore, resume, openReceipt, retryBackup, checkCard, ejectCard, openLibraryCheck

    var label: String {
        switch self {
        case .installCore: return "Install core"
        case .restartCore: return "Restart core"
        case .resume: return "Resume"
        case .openReceipt: return "Open receipt"
        case .retryBackup: return "Retry backup"
        case .checkCard: return "Check card again"
        case .ejectCard: return "Eject card"
        case .openLibraryCheck: return "See details"
        }
    }
}

struct Hero: Equatable {
    var kind: HeroKind
    var title: String
    var subtitle: String
    var action: HeroAction?
    // True when the headline is about the last card, so the rows show where
    // its files are instead of the general state.
    var aboutLastCard = false
}

// How long a verdict stays on the dial after the card has been taken out.
let safeVerdictAge: TimeInterval = 10 * 60
let unsafeVerdictAge: TimeInterval = 24 * 3600

func makeHero(_ s: PanelInput, now: Date = Date()) -> Hero {
    guard s.hasPolled else { return Hero(kind: .connecting, title: "Framelog", subtitle: "Connecting…") }
    guard s.coreReachable else {
        guard s.hasCatalog else {
            return Hero(
                kind: .notInstalled, title: "Set up Framelog",
                subtitle: "Install its core to start importing cards", action: .installCore)
        }
        return Hero(
            kind: .stopped, title: "Framelog’s core stopped",
            subtitle: s.crashReason ?? "Cards won’t import until it’s back", action: .restartCore)
    }
    if let a = s.activity, a.isBusy {
        return Hero(
            kind: .working, title: workingTitle(a, driveName: s.driveName),
            subtitle: workingSubtitle(a, now: now))
    }
    if s.isPaused {
        return Hero(
            kind: .paused, title: "Paused", subtitle: "New cards wait until you resume",
            action: .resume)
    }
    if let p = s.preview, shouldShowPreview(p, lastCard: s.lastCard) {
        return Hero(kind: .found, title: foundTitle(p), subtitle: foundSubtitle(p))
    }
    if let c = s.lastCard, verdictIsCurrent(c, mounted: s.lastCardIsMounted, now: now) {
        return cardHero(c, mounted: s.lastCardIsMounted, receipt: s.receipt)
    }
    if let b = s.backup, s.backupConfigured, backupNeedsUser(b, mounted: s.backupMounted) {
        return Hero(
            kind: .attention, title: "Backup isn’t finished",
            subtitle: b.lastOutcome == "failed" && !b.lastError.isEmpty
                ? b.lastError : "Some photos aren’t on \(s.driveName) yet",
            action: .retryBackup)
    }
    // Only with the drive connected: until then Retry can't help, and the
    // drive row already says it's missing.
    if let b = s.backup, s.backupConfigured, s.backupMounted, !b.catalogError.isEmpty {
        return Hero(
            kind: .attention, title: "Catalog isn’t backed up", subtitle: b.catalogError,
            action: .retryBackup)
    }
    if let c = s.libraryCheck, c.damaged > 0 {
        return Hero(
            kind: .attention, title: "\(damagedText(c.damaged)) found", subtitle: damagedSubtitle(c),
            action: .openLibraryCheck)
    }
    return Hero(kind: .ready, title: "Ready for a card", subtitle: librarySubtitle(s, now: now))
}

private func verdictIsCurrent(_ c: CardInfo, mounted: Bool, now: Date) -> Bool {
    if mounted { return true }
    guard let finished = ISO8601DateFormatter().date(from: c.finishedAt) else { return false }
    return now.timeIntervalSince(finished) < (c.safeToFormat ? safeVerdictAge : unsafeVerdictAge)
}

// A missing drive isn't worth a warning on its own; once it's back and the
// backup is still behind, it is.
private func backupNeedsUser(_ b: BackupInfo, mounted: Bool) -> Bool {
    b.lastOutcome == "failed" || (b.pending && mounted && !b.lastOutcome.isEmpty)
}

func cardHero(_ c: CardInfo, mounted: Bool, receipt: ReceiptInfo? = nil) -> Hero {
    if c.safeToFormat {
        var sub: String
        if c.filesTotal == 0 {
            sub = "No photos or videos on it"
        } else {
            sub = "\(cardSizeText(c)), every copy matches"
            if c.backupState == "not_configured" { sub = "\(cardSizeText(c)), copied to this Mac only" }
        }
        // Formatting deletes these, so the verdict must say so.
        if c.filesIgnored > 0 { sub += ". \(c.filesIgnored.formatted()) skipped by file type" }
        return Hero(
            kind: .safe, title: "\(c.volumeName) is safe to format", subtitle: sub,
            action: mounted ? .ejectCard : .openReceipt, aboutLastCard: true)
    }
    let onlyTheDrive = c.backupState == "drive_missing" && c.filesProblem == 0
    let subtitle =
        onlyTheDrive
        ? "Backup drive not connected, so it wasn’t checked"
        : c.problems.first
            ?? "\(plural(c.filesProblem, "file needs", "files need")) attention"
    // Another backup only helps when files are missing from the drive; it
    // never replaces a damaged copy.
    var backupHelps = c.backupState == "drive_missing" || c.backupState == "incomplete"
    if c.backupState == "incomplete", let receipt, receipt.card.id == c.id {
        backupHelps = receipt.files.contains { $0.state == "backup_missing" }
    }
    let action: HeroAction = backupHelps ? .retryBackup : mounted ? .checkCard : .openReceipt
    return Hero(
        kind: .attention, title: "Don’t format \(c.volumeName) yet", subtitle: subtitle,
        action: action, aboutLastCard: true)
}

func workingTitle(_ a: ActivityInfo, driveName: String) -> String {
    let card = a.volume ?? "the card"
    switch a.phase {
    case "scanning": return "Looking at \(card)"
    case "copying": return "Copying from \(card)"
    case "importing": return "Importing"
    case "backing_up": return "Backing up to \(driveName)"
    case "verifying": return "Verifying \(card)"
    default: return "Working"
    }
}

func workingSubtitle(_ a: ActivityInfo, now: Date) -> String {
    if a.total > 0 {
        let count = "\(a.done.formatted()) of \(a.total.formatted())"
        guard let eta = phaseETA(a, now: now) else { return count }
        return "\(count), \(etaString(eta))"
    }
    if a.done > 0 { return "\(a.done.formatted()) copied so far" }
    return a.phase == "backing_up" ? "Finding what’s missing" : "Finding what’s new"
}

func foundTitle(_ p: PreviewInfo) -> String {
    if p.filesTotal == 0 { return "\(p.volumeName) is empty" }
    return p.filesNew == 0
        ? "Nothing new on \(p.volumeName)" : "\(p.filesNew.formatted()) new on \(p.volumeName)"
}

func foundSubtitle(_ p: PreviewInfo) -> String {
    if p.filesTotal == 0 { return "No photos or videos on it" }
    if p.filesNew == 0 { return "\(plural(p.filesTotal, "file", "files")) already imported" }
    var parts: [String] = []
    if p.bytesNew > 0 { parts.append(byteString(p.bytesNew)) }
    if p.filesInLibrary > 0 { parts.append("\(p.filesInLibrary.formatted()) already imported") }
    return parts.joined(separator: ", ")
}

func librarySubtitle(_ s: PanelInput, now: Date) -> String {
    guard s.photoCount > 0 else { return "No photos imported yet" }
    let count = plural(s.photoCount, "photo", "photos")
    guard let last = s.lastImport, let when = relativeTime(iso: last, now: now) else { return count }
    return "\(count), last import \(when)"
}

// MARK: - Rows under the headline

enum RowTone { case normal, muted, good, warning }
enum RowIcon { case card, mac, drive, update }
enum RowTarget: Equatable { case cards, lastReceipt, settings, backupFolder, chooseDrive, update, none }

struct PanelRow: Equatable, Identifiable {
    var icon: RowIcon
    var label: String
    var value: String
    var tone: RowTone
    var target: RowTarget
    var id: String { "\(icon)" }
}

func makeRows(_ s: PanelInput, hero: Hero) -> [PanelRow] {
    // Only when nothing else is going on.
    guard hero.kind == .ready, let version = s.updateVersion else { return stateRows(s, hero: hero) }
    return stateRows(s, hero: hero) + [
        PanelRow(icon: .update, label: "Framelog \(version) is out", value: "Update", tone: .normal, target: .update)
    ]
}

private func stateRows(_ s: PanelInput, hero: Hero) -> [PanelRow] {
    switch hero.kind {
    case .connecting, .notInstalled, .working:
        return []
    case .stopped:
        return [PanelRow(icon: .mac, label: "Your library", value: "Not affected", tone: .good, target: .none)]
    case .found:
        let p = s.preview
        var row = PanelRow(
            icon: .card, label: "New files", value: p?.newFileTypes ?? "", tone: .normal, target: .none)
        if let n = p?.filesUnhandled, n > 0 {
            row.label = "Unknown type"
            row.value = plural(n, "file", "files")
            row.tone = .warning
            row.target = .settings
        }
        return row.value.isEmpty ? [driveRow(s)] : [row, driveRow(s)]
    default:
        guard let c = s.lastCard else { return [driveRow(s)] }
        guard hero.aboutLastCard else {
            return [
                PanelRow(
                    icon: .card, label: c.volumeName, value: verdictText(c),
                    tone: c.safeToFormat ? .good : .warning, target: .cards),
                driveRow(s),
            ]
        }
        guard c.filesTotal > 0 else { return [driveRow(s)] }
        return copyRows(s, card: c)
    }
}

// Where the photos are on the drive (backup.DestDir in the core), or the drive
// itself before the first backup. Nil when it isn't connected.
func backupFolder(path: String, exists: (String) -> Bool) -> String? {
    guard !path.isEmpty else { return nil }
    return [(path as NSString).appendingPathComponent("originals"), path].first(where: exists)
}

func verdictText(_ c: CardInfo) -> String { c.safeToFormat ? "Safe to format" : "Don’t format" }

private func driveRow(_ s: PanelInput) -> PanelRow {
    var row = PanelRow(icon: .drive, label: s.driveName, value: "Connected", tone: .muted, target: .backupFolder)
    if s.rcloneMissing {
        (row.label, row.value, row.tone) = ("Backup", "rclone isn’t installed", .warning)
        row.target = .settings
    } else if !s.backupConfigured {
        (row.label, row.value) = ("Backup", "Not set up")
        row.target = .chooseDrive
    } else if !s.backupMounted {
        (row.value, row.tone) = ("Not connected", .warning)
        row.target = .none
    }
    return row
}

// "141 of 141" for each place the card's files should be.
private func copyRows(_ s: PanelInput, card c: CardInfo) -> [PanelRow] {
    let receipt = s.receipt.flatMap { $0.card.id == c.id ? $0 : nil }
    func row(_ icon: RowIcon, _ label: String, _ n: Int?) -> PanelRow {
        guard let n = n ?? (c.safeToFormat ? c.filesTotal : nil) else {
            return PanelRow(icon: icon, label: label, value: "See receipt", tone: .muted, target: .lastReceipt)
        }
        return PanelRow(
            icon: icon, label: label, value: countText(n, of: c.filesTotal),
            tone: n >= c.filesTotal ? .good : .warning, target: .lastReceipt)
    }
    var rows = [row(.mac, "This Mac", receipt?.libraryVerified)]
    switch c.backupState {
    case "not_configured":
        rows.append(
            PanelRow(icon: .drive, label: "Backup", value: "Not set up", tone: .muted, target: .chooseDrive))
    case "drive_missing":
        rows.append(
            PanelRow(
                icon: .drive, label: s.driveName, value: "No copy checked", tone: .warning,
                target: .lastReceipt))
    default:
        var drive = row(.drive, s.driveName, receipt?.backupVerified)
        // Nothing to explain when every copy is there, so show the copies.
        if drive.tone == .good && s.backupMounted { drive.target = .backupFolder }
        rows.append(drive)
    }
    return rows
}

// Message for an eject_card response (nil json = core unreachable).
func ejectMessage(_ json: [String: Any]?, volume: String) -> String {
    guard let json else { return "Core didn’t respond" }
    if json["ok"] as? Bool == true { return "You can take \(volume) out now" }
    switch json["error"] as? String {
    case "eject_failed": return "\(volume) is in use. Close the apps using it, then try again"
    case "card_busy": return "Framelog is still using the card. Try again in a moment"
    case "no_card": return "\(volume) isn’t in the reader any more"
    case "unknown_command": return "Update the core first: Settings, then Reinstall core"
    default: return "Couldn’t eject \(volume). See log"
    }
}

func countText(_ n: Int, of total: Int) -> String { "\(n.formatted()) of \(total.formatted())" }

// MARK: - Steps

struct PanelStep: Equatable, Identifiable {
    enum State { case done, current, next }
    var phase: String
    var state: State
    var id: String { phase }

    var label: String {
        switch phase {
        case "copying": return "Copy"
        case "importing": return "Import"
        case "backing_up": return "Back up"
        case "verifying": return "Verify"
        default: return phase
        }
    }
}

// The scan is over in seconds and has its own headline, so it isn't a step.
// Empty for runs with a single step.
func makeSteps(phases: [String], current: String) -> [PanelStep] {
    let shown = phases.filter { $0 != "scanning" }
    guard shown.count > 1 else { return [] }
    let at = shown.firstIndex(of: current) ?? -1
    return shown.enumerated().map { i, p in
        PanelStep(phase: p, state: i < at ? .done : i == at ? .current : .next)
    }
}

// MARK: - Receipt

nonisolated struct ReceiptFile: Equatable {
    var path: String
    var size: Int64
    var state: String  // PROTOCOL.md §10 file states
    var library: String
    var detail: String

    var name: String { (path as NSString).lastPathComponent }
    var isProblem: Bool { state != "verified" && state != "ignored" }
}

nonisolated struct ReceiptInfo: Equatable {
    var card: CardInfo
    var libraryVerified: Int
    var backupVerified: Int
    var files: [ReceiptFile]  // problems first

    var problems: [ReceiptFile] { files.filter(\.isProblem) }
}

nonisolated extension ReceiptInfo {
    init?(json: [String: Any]?) {
        guard let json, json["ok"] as? Bool == true,
            let card = CardInfo(json: json["card"] as? [String: Any]),
            let files = json["files"] as? [[String: Any]]
        else { return nil }
        self.init(
            card: card,
            libraryVerified: json["library_verified"] as? Int ?? 0,
            backupVerified: json["backup_verified"] as? Int ?? 0,
            files: files.map {
                ReceiptFile(
                    path: $0["path"] as? String ?? "",
                    size: ($0["size"] as? NSNumber)?.int64Value ?? 0,
                    state: $0["state"] as? String ?? "",
                    library: $0["library"] as? String ?? "",
                    detail: $0["detail"] as? String ?? "")
            })
    }
}

// The line under a file on the receipt.
func fileExplanation(_ f: ReceiptFile, driveName: String) -> String {
    switch f.state {
    case "verified": return "In library as \((f.library as NSString).lastPathComponent)"
    case "ignored": return "Not imported: this file type is switched off"
    case "not_in_library": return "Not in your library"
    case "library_missing": return "Its library copy is gone"
    case "library_mismatch": return "Library copy differs from the card"
    case "backup_missing": return "Not on \(driveName) yet"
    case "backup_mismatch": return "\(driveName)’s copy differs from the card"
    case "card_unreadable": return "Couldn’t be read from the card"
    case "unhandled": return "Framelog doesn’t know this file type"
    default: return f.detail.isEmpty ? f.state : f.detail
    }
}

// "Dec 20, 9:37 PM, took 1 min, 2 sec"
func checkedText(_ c: CardInfo) -> String {
    let fmt = ISO8601DateFormatter()
    guard let end = fmt.date(from: c.finishedAt) else { return "" }
    let start = fmt.date(from: c.startedAt) ?? end
    var s = start.formatted(.dateTime.month(.abbreviated).day().hour().minute())
    let took = end.timeIntervalSince(start)
    if took >= 1 {
        s += ", took "
            + Duration.seconds(took).formatted(
                .units(allowed: [.hours, .minutes, .seconds], width: .abbreviated, maximumUnitCount: 2))
    }
    return s
}

// "Dec 18 – 20" from exiftool's "2026:12:18 19:24:55"; nil when unknown.
func shotText(_ c: CardInfo) -> String? {
    let fmt = DateFormatter()
    fmt.locale = Locale(identifier: "en_US_POSIX")
    fmt.dateFormat = "yyyy:MM:dd HH:mm:ss"
    guard let first = fmt.date(from: c.captureFirst) else { return nil }
    let last = fmt.date(from: c.captureLast) ?? first
    let day = Date.FormatStyle.dateTime.month(.abbreviated).day()
    if Calendar.current.isDate(first, inSameDayAs: last) || last < first { return first.formatted(day) }
    return (first..<last).formatted(.interval.month(.abbreviated).day())
}

// Date, count and size on the Recent cards list.
func cardListSubtitle(_ c: CardInfo) -> String {
    let size = cardSizeText(c)
    guard let d = ISO8601DateFormatter().date(from: c.finishedAt) else { return size }
    return "\(d.formatted(.dateTime.month(.abbreviated).day())), \(size)"
}
