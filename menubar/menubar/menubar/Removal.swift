import AppKit
import Foundation

// "Remove photos" in Settings: pick, see what was picked, confirm. The core
// moves the files (remove_photos, PROTOCOL.md §14).

// MARK: - Pure functions

nonisolated func removePhotosPayload(
    paths: [String], dryRun: Bool, fromBackup: Bool = false, expected: Int = 0
) -> String? {
    let obj: [String: Any] = [
        "command": "remove_photos", "paths": paths, "dry_run": dryRun,
        "from_backup": fromBackup, "expected": expected,
    ]
    guard let data = try? JSONSerialization.data(withJSONObject: obj, options: [.sortedKeys]) else {
        return nil
    }
    return String(data: data, encoding: .utf8)
}

struct RemovalPrompt: Equatable {
    var photos: Int
    var title: String
    var detail: String
    var backupOption: String?  // checkbox label; nil = nothing to remove there
}

// What to ask after the dry run; nil when there is nothing to remove.
func removalPrompt(_ json: [String: Any]?, driveName: String, backupConfigured: Bool, backupMounted: Bool)
    -> RemovalPrompt?
{
    guard let json, json["ok"] as? Bool == true, let photos = json["photos"] as? Int, photos > 0
    else { return nil }
    let bytes = (json["bytes"] as? NSNumber)?.int64Value ?? 0
    let onBackup = json["on_backup"] as? Int ?? 0
    var detail = "\(json["file_types"] as? String ?? ""), \(byteString(bytes))."
    detail += " To undo this before you empty the Trash, move them from the Trash to Photos/inbox and click Import."
    if backupConfigured && !backupMounted {
        detail += "\n\n\(driveName) isn’t connected, so any copies on it will stay there."
    }
    return RemovalPrompt(
        photos: photos, title: "Move \(plural(photos, "photo", "photos")) to the Trash?", detail: detail,
        backupOption: onBackup > 0
            ? "Also remove \(plural(onBackup, "copy", "copies")) from \(driveName)" : nil)
}

// Message for a remove_photos response (nil json = core unreachable).
func removePhotosMessage(_ json: [String: Any]?) -> String {
    guard let json else { return "Core didn’t respond" }
    if json["ok"] as? Bool == true {
        if json["photos"] as? Int == 0 { return "No photos or videos in that selection" }
        let removed = json["removed"] as? Int ?? 0
        let failed = json["failed"] as? Int ?? 0
        if failed == 0 { return "Moved \(plural(removed, "photo", "photos")) to the Trash" }
        return "Moved \(removed.formatted()) to the Trash · \(failed.formatted()) couldn’t be moved and are still in the library. See log"
    }
    switch json["error"] as? String {
    case "ingest_already_running": return "Framelog is busy. Try again when it’s done"
    case "outside_library": return "Choose photos inside Photos/originals"
    case "whole_library": return "That’s the whole library. Choose photos or folders inside it"
    case "selection_changed": return "Those photos changed in the meantime. Nothing was removed"
    case "backup_not_connected": return "The backup drive was disconnected. Nothing was removed"
    case "trash_unavailable": return "macOS’s trash command is missing. Nothing was removed"
    case "unknown_command": return "Update the core first: Settings, then Reinstall core"
    default: return "Couldn’t remove the photos. See log"
    }
}

// MARK: - The flow

extension FramelogStatus {
    func choosePhotosToRemove() {
        guard !isRemoving else { return }
        let picker = NSOpenPanel()
        picker.canChooseFiles = true
        picker.canChooseDirectories = true
        picker.allowsMultipleSelection = true
        picker.directoryURL = FramelogPaths.originalsDir
        picker.prompt = "Choose"
        picker.message = "Choose the photos or folders to remove. You’ll be asked before anything moves."
        NSApp.activate()
        guard picker.runModal() == .OK, !picker.urls.isEmpty else { return }
        let paths = picker.urls.map(\.path)
        guard let payload = removePhotosPayload(paths: paths, dryRun: true) else { return }
        isRemoving = true
        Task.detached {
            let json = askCore(payload, timeout: 120)
            await MainActor.run { self.confirmRemoval(of: paths, dryRun: json) }
        }
    }

    private func confirmRemoval(of paths: [String], dryRun: [String: Any]?) {
        guard
            let prompt = removalPrompt(
                dryRun, driveName: panel.driveName, backupConfigured: panel.backupConfigured,
                backupMounted: panel.backupMounted)
        else {
            isRemoving = false
            say(removePhotosMessage(dryRun))
            return
        }
        let alert = NSAlert()
        alert.messageText = prompt.title
        alert.informativeText = prompt.detail
        alert.addButton(withTitle: "Move to Trash").hasDestructiveAction = true
        alert.addButton(withTitle: "Cancel")
        var checkbox: NSButton?
        if let option = prompt.backupOption {
            let box = NSButton(checkboxWithTitle: option, target: nil, action: nil)
            box.sizeToFit()
            alert.accessoryView = box
            checkbox = box
        }
        NSApp.activate()
        guard alert.runModal() == .alertFirstButtonReturn,
            let payload = removePhotosPayload(
                paths: paths, dryRun: false, fromBackup: checkbox?.state == .on, expected: prompt.photos)
        else {
            isRemoving = false
            return
        }
        say("Moving photos to the Trash…")
        Task.detached {
            let json = askCore(payload, timeout: 3600)
            await MainActor.run {
                self.isRemoving = false
                self.say(removePhotosMessage(json))
                self.refresh()
            }
        }
    }
}
