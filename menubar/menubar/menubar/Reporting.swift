import Foundation

// Models + pure display functions for the richer status fields
// (PROTOCOL.md §3: "activity", "backup", "last_card") and the verify_card /
// backup_now commands. Everything here is side-effect free so it can be
// unit-tested without a running core — FramelogStatus only wires it up.

// MARK: - Models

// Live progress of the card → library → backup pipeline.
struct ActivityInfo: Equatable {
    var phase: String  // idle | copying | importing | backing_up | verifying
    var volume: String?
    var done: Int
    var total: Int  // 0 = unknown
    var currentFile: String?
    var startedAt: String? = nil  // RFC 3339; when the current phase began

    var isBusy: Bool { phase != "idle" }
}

extension ActivityInfo {
    init?(json: [String: Any]?) {
        guard let json, let phase = json["phase"] as? String else { return nil }
        self.init(
            phase: phase,
            volume: nonEmpty(json["volume"] as? String),
            done: json["done"] as? Int ?? 0,
            total: json["total"] as? Int ?? 0,
            currentFile: nonEmpty(json["current_file"] as? String),
            startedAt: nonEmpty(json["started_at"] as? String))
    }
}

// Outcome of the most recent backup attempt.
struct BackupInfo: Equatable {
    var pending: Bool
    var lastOutcome: String  // ok | failed | drive_missing | rclone_missing | "" (never ran)
    var lastError: String
    var lastRunAt: String
    var lastSuccessAt: String
    var filesFailed: Int
    // Library files changed by another app after they were backed up; the
    // backup kept the earlier (camera) version. Not a failure.
    var filesKept: Int = 0
    var path: String = ""  // configured backup root
    // Why the catalog couldn't be saved on the drive; "" when it was. The
    // photos themselves are backed up separately.
    var catalogError: String = ""
}

extension BackupInfo {
    init?(json: [String: Any]?) {
        guard let json else { return nil }
        self.init(
            pending: json["pending"] as? Bool ?? false,
            lastOutcome: json["last_outcome"] as? String ?? "",
            lastError: json["last_error"] as? String ?? "",
            lastRunAt: json["last_run_at"] as? String ?? "",
            lastSuccessAt: json["last_success_at"] as? String ?? "",
            filesFailed: json["files_failed"] as? Int ?? 0,
            filesKept: json["files_kept"] as? Int ?? 0,
            path: json["path"] as? String ?? "",
            catalogError: json["catalog_error"] as? String ?? "")
    }
}

// One end-to-end card verification (the "can I format this card?" answer).
nonisolated struct CardInfo: Equatable {
    var id: Int
    var volumeName: String
    var finishedAt: String
    var safeToFormat: Bool
    var filesTotal: Int
    var bytesTotal: Int64
    var filesVerified: Int
    var filesProblem: Int
    var filesNew: Int
    var filesExisting: Int
    // Verified files the automatic check confirmed by size and fingerprint
    // (unchanged since this card's last check) instead of re-reading them.
    var filesReused: Int = 0
    var fileTypes: String
    var cameraModels: String
    var backupState: String  // verified | not_configured | drive_missing | incomplete
    var problems: [String]
    var reportPath: String?
    var startedAt: String = ""
    // exiftool layout, "2026:12:18 19:24:55"
    var captureFirst: String = ""
    var captureLast: String = ""
    // Known types switched off in File types: not imported, don't block.
    var filesIgnored: Int = 0
}

nonisolated extension CardInfo {
    init?(json: [String: Any]?) {
        guard let json, let id = json["id"] as? Int else { return nil }
        self.init(
            id: id,
            volumeName: json["volume_name"] as? String ?? "Card",
            finishedAt: json["finished_at"] as? String ?? "",
            safeToFormat: json["safe_to_format"] as? Bool ?? false,
            filesTotal: json["files_total"] as? Int ?? 0,
            bytesTotal: (json["bytes_total"] as? NSNumber)?.int64Value ?? 0,
            filesVerified: json["files_verified"] as? Int ?? 0,
            filesProblem: json["files_problem"] as? Int ?? 0,
            filesNew: json["files_new"] as? Int ?? 0,
            filesExisting: json["files_existing"] as? Int ?? 0,
            fileTypes: json["file_types"] as? String ?? "",
            cameraModels: json["camera_models"] as? String ?? "",
            backupState: json["backup_state"] as? String ?? "",
            problems: json["problems"] as? [String] ?? [],
            reportPath: nonEmpty(json["report_path"] as? String))
        filesReused = json["files_reused"] as? Int ?? 0
        startedAt = json["started_at"] as? String ?? ""
        captureFirst = json["capture_first"] as? String ?? ""
        captureLast = json["capture_last"] as? String ?? ""
        filesIgnored = json["files_ignored"] as? Int ?? 0
    }

    // Parses a card_history response's "cards" array, newest first.
    static func history(json: [String: Any]?) -> [CardInfo] {
        guard let json, json["ok"] as? Bool == true, let cards = json["cards"] as? [[String: Any]]
        else { return [] }
        return cards.compactMap { CardInfo(json: $0) }
    }
}

// Quick "what's new on this card" preview, present while a card is mounted.
struct PreviewInfo: Equatable {
    var volumeName: String
    var checkedAt: String
    var filesTotal: Int
    var filesNew: Int
    var bytesNew: Int64
    var filesInLibrary: Int
    var filesIgnored: Int
    var filesUnhandled: Int
    var newFileTypes: String
}

extension PreviewInfo {
    init?(json: [String: Any]?) {
        guard let json, let name = json["volume_name"] as? String else { return nil }
        self.init(
            volumeName: name,
            checkedAt: json["checked_at"] as? String ?? "",
            filesTotal: json["files_total"] as? Int ?? 0,
            filesNew: json["files_new"] as? Int ?? 0,
            bytesNew: (json["bytes_new"] as? NSNumber)?.int64Value ?? 0,
            filesInLibrary: json["files_in_library"] as? Int ?? 0,
            filesIgnored: json["files_ignored"] as? Int ?? 0,
            filesUnhandled: json["files_unhandled"] as? Int ?? 0,
            newFileTypes: json["new_file_types"] as? String ?? "")
    }
}

// One row of the File types page.
struct FileTypeInfo: Equatable {
    var ext: String  // ".arw"
    var label: String
    var enabled: Bool
    var custom: Bool
}

extension FileTypeInfo {
    init?(json: [String: Any]) {
        guard let ext = json["ext"] as? String else { return nil }
        self.init(
            ext: ext,
            label: json["label"] as? String ?? "",
            enabled: json["enabled"] as? Bool ?? false,
            custom: json["custom"] as? Bool ?? false)
    }

    static func list(json: Any?) -> [FileTypeInfo] {
        (json as? [[String: Any]] ?? []).compactMap { FileTypeInfo(json: $0) }
    }
}

private nonisolated func nonEmpty(_ s: String?) -> String? {
    guard let s, !s.isEmpty else { return nil }
    return s
}

// MARK: - Formatting helpers

func plural(_ n: Int, _ one: String, _ many: String) -> String {
    "\(n.formatted()) \(n == 1 ? one : many)"
}

// "3 hours ago" for an RFC 3339 timestamp; nil if unparseable/empty.
func relativeTime(iso: String, now: Date = Date()) -> String? {
    guard let date = ISO8601DateFormatter().date(from: iso) else { return nil }
    let fmt = RelativeDateTimeFormatter()
    fmt.unitsStyle = .full
    fmt.dateTimeStyle = .named  // "yesterday", not "1 day ago"
    return fmt.localizedString(for: date, relativeTo: now)
}

func byteString(_ bytes: Int64) -> String {
    ByteCountFormatter.string(fromByteCount: bytes, countStyle: .file)
}

// MARK: - Card report

// The answer to "can I format it?", after a manual check.
func cardVerdictLine(_ c: CardInfo) -> String {
    c.safeToFormat
        ? "\(c.volumeName) is safe to format"
        : "Don't format \(c.volumeName) yet"
}

// "412 files, 23.4 GB", or just the count when the size is unknown.
func cardSizeText(_ c: CardInfo) -> String {
    let files = plural(c.filesTotal, "file", "files")
    return c.bytesTotal > 0 ? "\(files), \(byteString(c.bytesTotal))" : files
}

// Notification for a newly finished card report. Clicking it opens the
// receipt, so the body says so when there is one.
func cardNotification(_ c: CardInfo) -> (title: String, body: String) {
    if c.safeToFormat {
        guard c.filesTotal > 0 else {
            return ("\(c.volumeName) is safe to format", "No photos or videos were on the card.")
        }
        let where_ =
            c.backupState == "verified" ? "your library and the backup drive" : "your library"
        var body = "\(cardSizeText(c)) — every one found intact in \(where_)"
        body +=
            c.filesReused > 0
            ? " (\(c.filesReused) unchanged since the last check)." : ", checked byte-for-byte."
        if c.reportPath != nil { body += " Click for the receipt." }
        return ("\(c.volumeName) is safe to format", body)
    }
    var body = c.problems.first ?? "\(plural(c.filesProblem, "file needs", "files need")) attention."
    if c.problems.count > 1 { body += " (+\(c.problems.count - 1) more)" }
    return ("Don't format \(c.volumeName) yet", body)
}

// MARK: - Backup

// A warning line for the backup section, or nil when there's nothing to
// warn about. rclone_missing is left to the capability line.
func backupProblemLine(_ b: BackupInfo, configured: Bool) -> String? {
    guard configured else { return nil }
    switch b.lastOutcome {
    case "failed":
        let detail = b.lastError.isEmpty ? "see log" : b.lastError
        return "Backup failed: \(detail)"
    case "drive_missing" where b.pending:
        return "Backup waiting — drive wasn't connected"
    case "ok" where b.filesKept > 0:
        return "\(plural(b.filesKept, "library file was", "library files were")) changed by another app"
            + " — the backup kept the \(b.filesKept == 1 ? "original" : "originals")"
    default:
        return b.pending ? "Backup pending — not all photos are on the drive yet" : nil
    }
}

// Notification for a backup attempt that just failed, or nil.
func backupFailureNotification(_ b: BackupInfo) -> (title: String, body: String)? {
    guard b.lastOutcome == "failed" else { return nil }
    var body = b.lastError.isEmpty ? "See the log for details." : b.lastError
    if b.filesFailed > 0 {
        body += " (\(plural(b.filesFailed, "file", "files")) not backed up)"
    }
    return ("Backup failed", body)
}

// The catalog is backed up after the photos and can fail on its own. Shown
// beside any photo backup problem, not instead of it.
func catalogProblemLine(_ b: BackupInfo, configured: Bool) -> String? {
    guard configured, !b.catalogError.isEmpty else { return nil }
    return "Catalog not backed up: \(b.catalogError)"
}

// Notification when the catalog backup starts failing, or nil. Only the first
// failure in a row notifies; the panel keeps the warning until one works.
func catalogFailureNotification(_ b: BackupInfo, previousError: String) -> (title: String, body: String)? {
    guard !b.catalogError.isEmpty, previousError.isEmpty else { return nil }
    return ("Catalog not backed up", "\(b.catalogError). This is separate from your photos.")
}

// MARK: - Command results

// Message for a verify_card response (nil json = core unreachable).
func verifyResultMessage(_ json: [String: Any]?) -> String {
    guard let json else { return "Core didn't respond" }
    if json["ok"] as? Bool == true, let card = CardInfo(json: json["card"] as? [String: Any]) {
        return cardVerdictLine(card)
    }
    switch json["error"] as? String {
    case "no_card": return "No camera card is mounted"
    case "card_busy": return "The card is already being checked"
    case "verify_unavailable": return "Card checks need diskutil and rclone"
    case let code?: return "Verify failed (\(code))"
    case nil: return "Verify failed"
    }
}

// Message for a backup_now response (nil json = core unreachable).
func backupNowMessage(_ json: [String: Any]?) -> String {
    guard let json else { return "Core didn't respond" }
    if json["ok"] as? Bool == true {
        let copied = json["files_copied"] as? Int ?? 0
        switch json["outcome"] as? String {
        case "ok":
            if let e = json["catalog_error"] as? String, !e.isEmpty {
                return "Photos backed up, but not the catalog: \(e)"
            }
            return "Backup complete — \(plural(copied, "file", "files")) copied"
        case "drive_missing": return "Backup drive isn't connected"
        case "rclone_missing": return "rclone isn't installed"
        default:
            let err = json["backup_error"] as? String ?? ""
            return "Backup failed: \(err.isEmpty ? "see log" : err)"
        }
    }
    switch json["error"] as? String {
    case "backup_not_configured": return "No backup drive is set"
    case "ingest_already_running": return "Busy importing — try again shortly"
    case "ingest_paused": return "Framelog is paused"
    case let code?: return "Backup failed (\(code))"
    case nil: return "Backup failed"
    }
}

// Message for an ingest_now response (nil json = core unreachable).
func ingestNowMessage(_ json: [String: Any]?) -> String {
    guard let json else { return "Core didn't respond" }
    if json["ok"] as? Bool == true {
        return runCountsMessage(
            json, doneKey: "imported", verb: "Imported", nothing: "Nothing to import")
    }
    switch json["error"] as? String {
    case "ingest_already_running": return "Already importing or backing up"
    case "ingest_paused": return "Framelog is paused"
    case "internal_error", nil: return "Ingest failed — see log"
    case let code?: return "Ingest failed (\(code))"
    }
}

// Message for an outgest_now response (nil json = core unreachable).
func outgestNowMessage(_ json: [String: Any]?) -> String {
    guard let json else { return "Core didn't respond" }
    if json["ok"] as? Bool == true {
        return exportCountsMessage(json)
    }
    switch json["error"] as? String {
    case "outgest_already_running": return "Already filing exports"
    case "outgest_paused": return "Framelog is paused"
    case "internal_error", nil: return "Outgest failed — see log"
    case let code?: return "Outgest failed (\(code))"
    }
}

// Exports are skipped only when a file with that name is already filed. A
// different version needs the user, so say so instead of "skipped".
private func exportCountsMessage(_ json: [String: Any]) -> String {
    let moved = json["moved"] as? Int ?? 0
    let skipped = json["skipped"] as? Int ?? 0
    let failed = json["failed"] as? Int ?? 0
    var parts: [String] = []
    if moved > 0 { parts.append("Filed \(plural(moved, "file", "files"))") }
    if failed > 0 { parts.append("\(failed) failed") }
    if let different = json["skipped_different"] as? Int {
        if skipped > different { parts.append("\(skipped - different) already filed") }
        if different > 0 {
            parts.append(
                "\(plural(different, "export", "exports")) not filed: a different version is already there. See log"
            )
        }
    } else if skipped > 0 {
        parts.append("\(skipped) skipped, name already filed")  // older core
    }
    if failed > 0 && json["skipped_different"] as? Int ?? 0 == 0 { parts.append("see log") }
    return parts.isEmpty ? "No exports to file" : parts.joined(separator: " · ")
}

// "Imported 3 files · 1 skipped · 2 failed — see log"; zero parts are left out.
private func runCountsMessage(
    _ json: [String: Any], doneKey: String, verb: String, nothing: String
) -> String {
    let done = json[doneKey] as? Int ?? 0
    let skipped = json["skipped"] as? Int ?? 0
    let failed = json["failed"] as? Int ?? 0
    guard done + skipped + failed > 0 else { return nothing }
    var parts = ["\(verb) \(plural(done, "file", "files"))"]
    if skipped > 0 { parts.append("\(skipped) skipped") }
    if failed > 0 { parts.append("\(failed) failed — see log") }
    return parts.joined(separator: " · ")
}

// MARK: - Card preview

func previewNotification(_ p: PreviewInfo) -> (title: String, body: String) {
    if p.filesTotal == 0 {
        return ("\(p.volumeName) inserted", "No photos or videos on this card.")
    }
    if p.filesNew == 0 {
        return (
            "\(p.volumeName): nothing new",
            "All \(plural(p.filesTotal, "file is", "files are")) already in your library. Checking them now."
        )
    }
    var body = "\(plural(p.filesNew, "new file", "new files")) to import"
    if p.bytesNew > 0 { body += " (\(byteString(p.bytesNew)))" }
    if p.filesInLibrary > 0 { body += ", \(p.filesInLibrary) already in your library" }
    return ("\(p.volumeName) inserted", body + ".")
}

// The preview belongs to the card run in progress; once that run's report
// exists (finished after the preview was taken) the verdict replaces it.
func shouldShowPreview(_ p: PreviewInfo, lastCard: CardInfo?) -> Bool {
    guard let lastCard else { return true }
    let fmt = ISO8601DateFormatter()
    guard let checked = fmt.date(from: p.checkedAt),
        let finished = fmt.date(from: lastCard.finishedAt)
    else { return true }
    return checked > finished
}

// MARK: - File types

// The enabled list after toggling ext, or nil when that would switch off
// the last type (the core rejects an empty list).
func importTypesAfterToggling(_ types: [FileTypeInfo], ext: String) -> [String]? {
    var enabled = types.filter(\.enabled).map(\.ext)
    if let i = enabled.firstIndex(of: ext) {
        enabled.remove(at: i)
    } else {
        enabled.append(ext)
    }
    return enabled.isEmpty ? nil : enabled.sorted()
}

// The enabled list with a user-typed extension added ("insv", ".INSV"),
// or nil if the input isn't a plausible extension.
func importTypesAdding(_ types: [FileTypeInfo], typed: String) -> [String]? {
    var ext = typed.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    if !ext.hasPrefix(".") { ext = "." + ext }
    let body = ext.dropFirst()
    guard (1...10).contains(body.count), body.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber) })
    else { return nil }
    var enabled = Set(types.filter(\.enabled).map(\.ext))
    enabled.insert(ext)
    return enabled.sorted()
}

// JSON for set_import_types; nil types = reset to defaults.
func importTypesPayload(_ types: [String]?) -> String {
    var obj: [String: Any] = ["command": "set_import_types"]
    if let types {
        obj["types"] = types
    } else {
        obj["types"] = NSNull()
    }
    guard let data = try? JSONSerialization.data(withJSONObject: obj, options: [.sortedKeys]),
        let str = String(data: data, encoding: .utf8)
    else { return "{\"command\":\"set_import_types\"}" }
    return str
}

func setImportTypesMessage(_ json: [String: Any]?) -> String? {
    guard let json else { return "Core didn't respond" }
    if json["ok"] as? Bool == true { return nil }
    switch json["error"] as? String {
    case "invalid_file_type": return "That file type can't be imported"
    case let code?: return "Couldn't change file types (\(code))"
    case nil: return "Couldn't change file types"
    }
}
