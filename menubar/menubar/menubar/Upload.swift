import AppKit
import Combine
import Foundation
import SwiftUI

// "Upload to Photo Maps": pick web exports, see what would happen, answer for the
// ones already posted, upload as drafts. The core does the sending
// (upload_photos, PROTOCOL.md §16).

// MARK: - Pure functions

enum UploadAction: String {
    case new, replace, skip
    case uploadAsNew = "upload_as_new"
}

struct UploadMatch: Equatable, Hashable {
    var name: String
    var status: String
}

struct UploadRow: Equatable, Identifiable {
    var path: String
    var name: String  // the link a new photo would get
    var suggestedName: String
    var result: String
    var detail: String
    var hasLocation: Bool
    var hasDate: Bool
    var matches: [UploadMatch]
    // nil while the user still has to choose.
    var action: UploadAction?
    var replacing: String

    var id: String { path }
    var fileName: String { (path as NSString).lastPathComponent }
    // Nothing left to do with it, so the list keeps it folded away.
    var isArchived: Bool { result == "already_uploaded" }
    var needsChoice: Bool { result == "same_shot" || result == "name_taken" }

    // What the row says under the filename.
    var note: String {
        switch result {
        case "unsupported": return detail
        case "already_uploaded": return "Already uploaded"
        case "same_shot": return "This shot is already posted"
        case "name_taken": return "Another photo has this link"
        default:
            let missing = [hasLocation ? nil : "location", hasDate ? nil : "date"].compactMap { $0 }
            return missing.isEmpty ? "New" : "New · no \(missing.joined(separator: " or "))"
        }
    }
}

nonisolated func uploadRows(_ json: [String: Any]?) -> [UploadRow] {
    guard let files = json?["files"] as? [[String: Any]] else { return [] }
    return files.compactMap { f in
        guard let path = f["path"] as? String, let result = f["result"] as? String else { return nil }
        let matches = (f["matches"] as? [[String: Any]] ?? []).compactMap { m -> UploadMatch? in
            guard let name = m["friendly_name"] as? String else { return nil }
            return UploadMatch(name: name, status: m["status"] as? String ?? "")
        }
        let action: UploadAction?
        switch result {
        case "new": action = .new
        case "unsupported", "already_uploaded": action = .skip
        default: action = nil
        }
        return UploadRow(
            path: path, name: f["friendly_name"] as? String ?? "",
            suggestedName: f["suggested_name"] as? String ?? "", result: result,
            detail: f["detail"] as? String ?? "", hasLocation: f["has_location"] as? Bool ?? false,
            hasDate: f["has_date"] as? Bool ?? false, matches: matches, action: action,
            replacing: matches.first?.name ?? "")
    }
}

// What still wants looking at, then what is already on the site.
nonisolated func splitArchived(_ rows: [UploadRow]) -> (shown: [UploadRow], archived: [UploadRow]) {
    (rows.filter { !$0.isArchived }, rows.filter(\.isArchived))
}

// Upload is allowed once every row has an answer and something is being sent.
nonisolated func canUpload(_ rows: [UploadRow]) -> Bool {
    rows.allSatisfy { $0.action != nil } && rows.contains { $0.action != .skip }
}

nonisolated func uploadPayload(_ rows: [UploadRow]) -> String? {
    let files: [[String: String]] = rows.compactMap { row in
        guard let action = row.action, action != .skip else { return nil }
        let name: String
        switch action {
        case .replace: name = row.replacing
        case .uploadAsNew: name = row.suggestedName
        case .new, .skip: name = row.name
        }
        return ["path": row.path, "action": action.rawValue, "friendly_name": name]
    }
    guard !files.isEmpty else { return nil }
    return corePayload(["command": "upload_photos", "files": files])
}

nonisolated func corePayload(_ object: [String: Any]) -> String? {
    guard let data = try? JSONSerialization.data(withJSONObject: object, options: [.sortedKeys]) else {
        return nil
    }
    return String(data: data, encoding: .utf8)
}

// Message for an error code from upload_photos or set_upload_config.
nonisolated func uploadErrorMessage(_ code: String?) -> String {
    switch code {
    case "upload_not_configured": return "Set the site address and token first"
    case "upload_unauthorized": return "The site refused the token"
    case "upload_unreachable": return "Couldn’t reach the site"
    case "upload_already_running": return "An upload is already running"
    case "outside_web_folder": return "Choose files inside Photos/processed/web"
    case "invalid_upload_config":
        return "That didn’t save. Use an https address and the whole token"
    case "unknown_command": return "Update the core first: Settings, then Reinstall core"
    default: return "Couldn’t upload. See log"
    }
}

nonisolated func uploadResultMessage(_ json: [String: Any]?) -> String {
    guard let json else { return "Core didn’t respond" }
    guard json["ok"] as? Bool == true else { return uploadErrorMessage(json["error"] as? String) }
    let results = json["results"] as? [[String: Any]] ?? []
    func count(_ outcome: String) -> Int { results.filter { $0["outcome"] as? String == outcome }.count }
    var parts = ["Uploaded \(count("uploaded"))"]
    if count("skipped") > 0 { parts.append("\(count("skipped")) skipped") }
    if count("failed") > 0 { parts.append("\(count("failed")) failed (see log)") }
    var message = parts.joined(separator: " · ")
    if let error = json["error"] as? String, !error.isEmpty {
        message += ". Stopped early: \(uploadErrorMessage(error))"
    } else if results.contains(where: { $0["status"] as? String == "draft" }) {
        message += ". Check drafts in the site’s admin"
    }
    return message
}

// MARK: - The flow

final class UploadModel: ObservableObject {
    @Published var rows: [UploadRow] = []
    @Published private(set) var busy: String?  // what is happening, nil when idle
    @Published private(set) var message = ""
    @Published private(set) var siteURL = ""
    @Published private(set) var configured = false

    func refresh() {
        Task.detached {
            let upload = askCore("{\"command\":\"status\"}")?["upload"] as? [String: Any]
            await MainActor.run {
                self.siteURL = upload?["url"] as? String ?? ""
                self.configured = upload?["configured"] as? Bool ?? false
            }
        }
    }

    func setUp() {
        let url = NSTextField(string: siteURL)
        url.placeholderString = "https://your-site.example"
        let token = NSSecureTextField(string: "")
        token.placeholderString = configured ? "Token (blank keeps the saved one)" : "Upload token"
        let stack = NSStackView(views: [url, token])
        stack.orientation = .vertical
        stack.frame = NSRect(x: 0, y: 0, width: 280, height: 56)
        url.widthAnchor.constraint(equalToConstant: 280).isActive = true
        token.widthAnchor.constraint(equalToConstant: 280).isActive = true
        let alert = NSAlert()
        alert.messageText = "Photo Maps"
        alert.informativeText = "The token is kept in your Keychain. Complete photos are published; the rest arrive as drafts."
        alert.accessoryView = stack
        alert.addButton(withTitle: "Save")
        alert.addButton(withTitle: "Cancel")
        NSApp.activate()
        guard alert.runModal() == .alertFirstButtonReturn,
            let payload = corePayload([
                "command": "set_upload_config", "url": url.stringValue, "token": token.stringValue,
            ])
        else { return }
        Task.detached {
            let json = askCore(payload, timeout: 30)
            await MainActor.run {
                self.message =
                    json?["ok"] as? Bool == true ? "Saved" : uploadErrorMessage(json?["error"] as? String)
                self.refresh()
            }
        }
    }

    // True once a check of the chosen files has started.
    @discardableResult
    func choose() -> Bool {
        guard busy == nil else { return false }
        let picker = NSOpenPanel()
        picker.canChooseFiles = true
        picker.canChooseDirectories = true
        picker.allowsMultipleSelection = true
        picker.directoryURL = FramelogPaths.webExportsDir
        picker.prompt = "Check"
        picker.message = "Choose web exports or folders. You’ll see what happens before anything is sent."
        NSApp.activate()
        guard picker.runModal() == .OK, !picker.urls.isEmpty,
            let payload = corePayload([
                "command": "upload_photos", "dry_run": true, "paths": picker.urls.map(\.path),
            ])
        else { return false }
        busy = "Checking…"
        message = ""
        rows = []
        Task.detached {
            let json = askCore(payload, timeout: 900, maxBytes: 16 << 20)
            await MainActor.run {
                self.busy = nil
                self.rows = uploadRows(json)
                if json?["ok"] as? Bool != true {
                    self.message = json == nil ? "Core didn’t respond" : uploadErrorMessage(json?["error"] as? String)
                } else if self.rows.isEmpty {
                    self.message = "Nothing to upload there"
                }
            }
        }
        return true
    }

    func upload() {
        guard busy == nil, canUpload(rows), let payload = uploadPayload(rows) else { return }
        busy = "Uploading…"
        message = ""
        Task.detached {
            let json = askCore(payload, timeout: 4 * 3600, maxBytes: 16 << 20)
            await MainActor.run {
                self.busy = nil
                self.message = uploadResultMessage(json)
                if json?["ok"] as? Bool == true { self.rows = [] }
            }
        }
    }
}

// MARK: - The main screen's row

nonisolated func photoMapsValue(busy: String?, waiting: Int) -> String {
    if let busy { return busy }
    return waiting > 0 ? "\(waiting.formatted()) to review" : "Upload…"
}

// Shown once a site is set up. Goes straight to the file picker, unless there
// is already a run or a list to come back to.
struct PhotoMapsRow: View {
    @ObservedObject var model: UploadModel
    var open: () -> Void

    private var waiting: Int { splitArchived(model.rows).shown.count }

    var body: some View {
        Button {
            if model.busy != nil || waiting > 0 || model.choose() { open() }
        } label: {
            HStack(spacing: 9) {
                Image(systemName: "map")
                    .font(.system(size: 14))
                    .frame(width: 20)
                    .foregroundStyle(Color.panelMuted)
                    .accessibilityHidden(true)
                Text("Photo Maps").lineLimit(1)
                Spacer(minLength: 8)
                Text(photoMapsValue(busy: model.busy, waiting: waiting))
                    .foregroundStyle(Color.panelMuted)
                    .lineLimit(1)
                Chevron()
            }
            .font(.system(size: 14))
            .frame(minHeight: 42)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}

// MARK: - The page

struct UploadPage: View {
    @ObservedObject var model: UploadModel
    var back: () -> Void
    @State private var showArchived = false

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            PageHeader(title: "Upload", back: back)
            Text("Photos with a title, caption, alt text, location and date are published. The rest are drafts.")
                .font(.system(size: 13))
                .foregroundStyle(Color.panelMuted)
                .fixedSize(horizontal: false, vertical: true)
            RowBox {
                LinkRow(label: "Site", value: model.configured ? model.siteURL : "Not set up") {
                    model.setUp()
                }
            }
            ScrollView {
                let split = splitArchived(model.rows)
                VStack(spacing: 12) {
                    if !split.shown.isEmpty {
                        RowBox {
                            ForEach($model.rows) { $row in
                                if !row.isArchived { UploadRowView(row: $row) }
                            }
                        }
                    }
                    if !split.archived.isEmpty { archive(count: split.archived.count) }
                }
            }
            .scrollBounceBehavior(.basedOnSize)
            if let busy = model.busy {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text(busy)
                }
                .font(.system(size: 12.5))
            } else if !model.message.isEmpty {
                Text(model.message).font(.system(size: 12.5)).fixedSize(horizontal: false, vertical: true)
            }
            HStack(spacing: 8) {
                WideButton(label: "Choose…") { model.choose() }
                    .disabled(!model.configured || model.busy != nil)
                if !model.rows.isEmpty {
                    WideButton(label: "Upload", tint: .panelBlue, textColor: .onBlue) { model.upload() }
                        .disabled(!canUpload(model.rows) || model.busy != nil)
                }
            }
        }
        .onAppear { model.refresh() }
    }

    private func archive(count: Int) -> some View {
        RowBox {
            Button {
                showArchived.toggle()
            } label: {
                HStack(spacing: 8) {
                    Text("Already uploaded")
                    Spacer(minLength: 8)
                    Text(count.formatted()).foregroundStyle(Color.panelMuted).monospacedDigit()
                    Chevron().rotationEffect(.degrees(showArchived ? 90 : 0))
                }
                .font(.system(size: 14))
                .frame(minHeight: 40)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityValue(showArchived ? "expanded" : "collapsed")
            if showArchived {
                ForEach($model.rows) { $row in
                    if row.isArchived { UploadRowView(row: $row) }
                }
            }
        }
    }
}

private struct UploadRowView: View {
    @Binding var row: UploadRow

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(row.fileName).lineLimit(1).truncationMode(.middle)
            Text(row.note)
                .font(.system(size: 12.5))
                .foregroundStyle(row.needsChoice ? Color.panelWarn : .panelMuted)
                .fixedSize(horizontal: false, vertical: true)
            if row.needsChoice {
                if row.matches.count > 1 {
                    Picker("Replace which", selection: $row.replacing) {
                        ForEach(row.matches, id: \.self) { Text($0.name).tag($0.name) }
                    }
                } else {
                    Text(row.replacing).font(.system(size: 12.5)).lineLimit(1).truncationMode(.middle)
                }
                Picker("What to do", selection: $row.action) {
                    Text("Replace").tag(Optional(UploadAction.replace))
                    Text("Upload as new").tag(Optional(UploadAction.uploadAsNew))
                    Text("Skip").tag(Optional(UploadAction.skip))
                }
                .pickerStyle(.segmented)
                .labelsHidden()
            }
        }
        .font(.system(size: 14))
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.vertical, 8)
    }
}
