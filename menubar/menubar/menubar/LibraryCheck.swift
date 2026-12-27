import AppKit
import SwiftUI

// The library check: Framelog re-reads every photo and its backup copy once a
// month (PROTOCOL.md §15). The core does the work; this shows it.

nonisolated struct LibraryCheckInfo: Equatable {
    var running = false
    var place = ""  // library | backup
    var done = 0
    var total = 0
    var libraryCheckedAt = ""
    var backupCheckedAt = ""
    var damaged = 0
    var repairable = 0
    var changed = 0
    var libraryMissing = 0
    var backupMissing = 0
    var error = ""
}

nonisolated extension LibraryCheckInfo {
    init?(json: [String: Any]?) {
        guard let json else { return nil }
        func n(_ key: String) -> Int { json[key] as? Int ?? 0 }
        func s(_ key: String) -> String { json[key] as? String ?? "" }
        self.init(
            running: json["running"] as? Bool ?? false, place: s("place"), done: n("done"), total: n("total"),
            libraryCheckedAt: s("library_checked_at"), backupCheckedAt: s("backup_checked_at"),
            damaged: n("damaged"), repairable: n("repairable"), changed: n("changed"),
            libraryMissing: n("library_missing"), backupMissing: n("backup_missing"), error: s("error"))
    }

    var fraction: Double { total > 0 ? Double(done) / Double(total) : 0 }
}

nonisolated struct LibraryProblem: Equatable, Identifiable {
    var path: String
    var place: String
    var state: String
    var repairable: Bool

    var id: String { place + path }
    var name: String { (path as NSString).lastPathComponent }

    static func list(json: [String: Any]?) -> [LibraryProblem]? {
        guard json?["ok"] as? Bool == true, let all = json?["problems"] as? [[String: Any]] else { return nil }
        return all.map {
            LibraryProblem(
                path: $0["path"] as? String ?? "", place: $0["place"] as? String ?? "",
                state: $0["state"] as? String ?? "", repairable: $0["repairable"] as? Bool ?? false)
        }
    }
}

// MARK: - Wording

func damagedText(_ n: Int) -> String { plural(n, "damaged file", "damaged files") }

func damagedSubtitle(_ c: LibraryCheckInfo) -> String {
    if c.repairable == c.damaged { return "Your other copy can replace \(c.damaged == 1 ? "it" : "them")" }
    if c.repairable == 0 { return "No good copy to repair from was found" }
    return "\(c.repairable.formatted()) can be replaced by your other copy"
}

// The value next to "Library check" in Settings.
func libraryCheckValue(_ c: LibraryCheckInfo, now: Date = Date()) -> String {
    if c.damaged > 0 { return "\(c.damaged.formatted()) damaged" }
    if c.running { return c.fraction.formatted(.percent.precision(.fractionLength(0))) }
    return relativeTime(iso: c.libraryCheckedAt, now: now) ?? "Not done yet"
}

func checkedWhen(_ iso: String, now: Date = Date()) -> String {
    relativeTime(iso: iso, now: now).map { "Checked \($0)" } ?? "Not all checked yet"
}

func problemExplanation(_ p: LibraryProblem, driveName: String) -> String {
    let other = p.place == "library" ? driveName : "This Mac"
    let here = p.place == "library" ? "this Mac" : driveName
    switch p.state {
    case "damaged":
        return "Damaged on \(here). " + (p.repairable ? "\(other) can replace it" : "No good copy was found")
    case "missing": return p.place == "library" ? "Not in the library any more" : "Not on \(driveName) yet"
    case "changed": return "Another app saved to it on \(here) after import"
    default: return p.state
    }
}

func checkLibraryMessage(_ json: [String: Any]?) -> String? {
    guard let json else { return "Core didn’t respond" }
    if json["ok"] as? Bool == true { return nil }
    switch json["error"] as? String {
    case "ingest_paused": return "Resume Framelog first"
    case "unknown_command": return "Update the core first: Settings, then Reinstall core"
    default: return "Couldn’t start the check. See log"
    }
}

func repairMessage(_ json: [String: Any]?, driveName: String) -> String {
    guard let json else { return "Core didn’t respond" }
    if json["ok"] as? Bool == true {
        let repaired = json["repaired"] as? Int ?? 0
        let failed = json["failed"] as? Int ?? 0
        if failed == 0 { return "Repaired \(plural(repaired, "file", "files"))" }
        return "Repaired \(repaired.formatted()), \(failed.formatted()) couldn’t be. See log"
    }
    switch json["error"] as? String {
    case "ingest_already_running": return "Framelog is busy. Try again when it’s done"
    case "selection_changed": return "The results just changed. Look again, then repair"
    case "backup_not_connected": return "Connect \(driveName) first"
    case "trash_unavailable": return "macOS’s trash command is missing. Nothing was changed"
    default: return "Couldn’t repair. See log"
    }
}

// MARK: - Actions

extension FramelogStatus {
    func checkLibrary(stop: Bool = false) {
        Task.detached {
            let json = askCore("{\"command\":\"check_library\",\"stop\":\(stop)}", timeout: 30)
            await MainActor.run { self.say(checkLibraryMessage(json)) }
            // The core starts or stops within a moment.
            try? await Task.sleep(for: .seconds(0.5))
            await MainActor.run { self.refresh() }
        }
    }

    func loadLibraryProblems() {
        Task.detached {
            let json = askCore("{\"command\":\"library_report\"}", timeout: 15, maxBytes: 4 << 20)
            guard let problems = LibraryProblem.list(json: json) else { return }
            await MainActor.run { self.libraryProblems = problems }
        }
    }

    func repairPhotos() {
        guard let count = panel.libraryCheck?.repairable, count > 0, !isRepairing else { return }
        let alert = NSAlert()
        alert.messageText = "Replace \(damagedText(count))?"
        alert.informativeText =
            "Framelog copies the good version over from your other copy and moves "
            + "\(count == 1 ? "the damaged file" : "the damaged files") to the Trash."
        alert.addButton(withTitle: "Replace")
        alert.addButton(withTitle: "Cancel")
        NSApp.activate()
        guard alert.runModal() == .alertFirstButtonReturn else { return }
        isRepairing = true
        let drive = panel.driveName
        Task.detached {
            let json = askCore("{\"command\":\"repair_photos\",\"expected\":\(count)}", timeout: 3600)
            await MainActor.run {
                self.isRepairing = false
                self.say(repairMessage(json, driveName: drive))
                self.loadLibraryProblems()
                self.refresh()
            }
        }
    }
}

// MARK: - Page

struct LibraryCheckPage: View {
    @EnvironmentObject var status: FramelogStatus
    var back: () -> Void

    private var check: LibraryCheckInfo { status.panel.libraryCheck ?? LibraryCheckInfo() }
    private var drive: String { status.panel.driveName }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            PageHeader(title: "Library check", back: back)
            Text("Once a month, Framelog reads every photo again to make sure it’s still exactly what you imported.")
                .font(.system(size: 13))
                .foregroundStyle(Color.panelMuted)
                .fixedSize(horizontal: false, vertical: true)
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 12) {
                    RowBox {
                        fact("This Mac", checkedWhen(check.libraryCheckedAt))
                        if status.panel.backupConfigured { fact(drive, checkedWhen(check.backupCheckedAt)) }
                    }
                    if check.running { progress }
                    if !check.error.isEmpty {
                        Label(check.error, systemImage: "exclamationmark.triangle")
                            .font(.system(size: 12.5))
                            .foregroundStyle(Color.panelWarn)
                    }
                    if status.libraryProblems.isEmpty {
                        if !check.libraryCheckedAt.isEmpty {
                            Text("Everything matched.").font(.system(size: 13)).foregroundStyle(Color.panelGood)
                        }
                    } else {
                        ForEach(status.libraryProblems) { row($0) }
                    }
                }
            }
            .scrollBounceBehavior(.basedOnSize)
            if let note = status.note {
                Text(note).font(.system(size: 12.5)).frame(maxWidth: .infinity)
            }
            if check.repairable > 0 {
                WideButton(
                    label: status.isRepairing ? "Repairing…" : "Repair \(plural(check.repairable, "file", "files"))",
                    tint: .tintWarn, textColor: .onWarn
                ) { status.repairPhotos() }
                .disabled(status.isRepairing)
            }
            WideButton(label: check.running ? "Stop" : "Check now") {
                status.checkLibrary(stop: check.running)
            }
            .disabled(!status.panel.coreReachable || status.isRepairing)
            .tooltip(
                check.running
                    ? "It carries on another day"
                    : "Reads everything again. A big library can take hours, and cards still come first")
        }
        .onAppear { status.loadLibraryProblems() }
        .onChange(of: check.running) { status.loadLibraryProblems() }
        .onChange(of: check.damaged) { status.loadLibraryProblems() }
    }

    private func fact(_ label: String, _ value: String) -> some View {
        HStack {
            Text(label).lineLimit(1)
            Spacer(minLength: 8)
            Text(value).foregroundStyle(Color.panelMuted)
        }
        .font(.system(size: 14))
        .frame(minHeight: 40)
    }

    private var progress: some View {
        VStack(alignment: .leading, spacing: 5) {
            ProgressView(value: check.fraction).tint(.panelBlue)
            Text("Reading \(check.place == "backup" ? drive : "this Mac"), \(countText(check.done, of: check.total))")
                .font(.system(size: 12.5))
                .monospacedDigit()
                .foregroundStyle(Color.panelMuted)
        }
    }

    private func row(_ p: LibraryProblem) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(p.name).font(.system(size: 12.5, design: .monospaced)).lineLimit(1).truncationMode(.middle)
            Text(problemExplanation(p, driveName: drive))
                .font(.system(size: 12.5))
                .foregroundStyle(p.state == "damaged" ? Color.panelWarn : .panelMuted)
                .fixedSize(horizontal: false, vertical: true)
        }
        .accessibilityElement(children: .combine)
    }
}
