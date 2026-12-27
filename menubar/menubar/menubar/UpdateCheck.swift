import AppKit
import Foundation

// Asks GitHub once a day whether a newer Framelog is out. Nothing about the
// user or their photos is sent. It never installs anything by itself.

let checkForUpdatesKey = "checkForUpdates"
private let latestVersionKey = "latestVersion"
private let updateCheckedKey = "updateCheckedAt"
private let releasesPage = URL(string: "https://github.com/thevedantmodi/framelog/releases/latest")!

// Quits Framelog first, so the new version can replace it.
let updateCommand =
    "killall Framelog; brew update && brew upgrade --cask framelog"
    + " && xattr -dr com.apple.quarantine /Applications/Framelog.app && open -a Framelog"

// "1.10.0" is newer than "1.9.2". Anything but numbers is never newer, so a
// development build stays quiet.
nonisolated func isNewer(_ version: String, than current: String) -> Bool {
    func numbers(_ s: String) -> [Int]? {
        let parts = s.split(separator: ".", omittingEmptySubsequences: false).map { Int($0) }
        return parts.contains(nil) ? nil : parts.compactMap { $0 }
    }
    guard let a = numbers(version), let b = numbers(current) else { return false }
    for i in 0..<max(a.count, b.count) {
        let (x, y) = (i < a.count ? a[i] : 0, i < b.count ? b[i] : 0)
        if x != y { return x > y }
    }
    return false
}

// The version in GitHub's answer about the latest release.
nonisolated func releaseVersion(_ data: Data) -> String? {
    guard let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
        let tag = json["tag_name"] as? String, tag.hasPrefix("v")
    else { return nil }
    return String(tag.dropFirst())
}

extension FramelogStatus {
    // Called on every poll; asks at most once a day, whether or not it worked.
    func checkForUpdate(now: Date = Date()) {
        #if DEBUG
            if isDemoMode {
                panel.updateVersion = demoUpdateVersion
                return
            }
        #endif
        let defaults = UserDefaults.standard
        guard defaults.object(forKey: checkForUpdatesKey) as? Bool ?? true else {
            panel.updateVersion = nil
            return
        }
        let latest = defaults.string(forKey: latestVersionKey) ?? ""
        panel.updateVersion = isNewer(latest, than: bundledVersion ?? "") ? latest : nil
        if let last = defaults.object(forKey: updateCheckedKey) as? Date, abs(now.timeIntervalSince(last)) < 24 * 3600 {
            return
        }
        defaults.set(now, forKey: updateCheckedKey)
        Task {
            let url = URL(string: "https://api.github.com/repos/thevedantmodi/framelog/releases/latest")!
            guard let (data, _) = try? await URLSession(configuration: .ephemeral).data(from: url),
                let version = releaseVersion(data)
            else { return }
            defaults.set(version, forKey: latestVersionKey)
            refresh()
        }
    }

    func showUpdate() {
        guard let version = panel.updateVersion else { return }
        let alert = NSAlert()
        alert.messageText = "Framelog \(version) is out"
        alert.informativeText =
            "To update, copy the command and paste it into Terminal. It closes Framelog and opens the new version."
            + "\n\nInstalled it without Homebrew? Download it from the release page."
        alert.addButton(withTitle: "Copy Command")
        alert.addButton(withTitle: "What’s New")
        alert.addButton(withTitle: "Later")
        NSApp.activate()
        switch alert.runModal() {
        case .alertFirstButtonReturn:
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(updateCommand, forType: .string)
            say("Copied. Paste it into Terminal")
        case .alertSecondButtonReturn: NSWorkspace.shared.open(releasesPage)
        default: break
        }
    }
}
