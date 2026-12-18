import SwiftUI

@main
struct menubarApp: App {
    @StateObject private var status = FramelogStatus()

    var body: some Scene {
        MenuBarExtra {
            ContentView()
                .environmentObject(status)
        } label: {
            // Icon alone when idle; icon + progress bar during a run, then
            // icon + ✓ (or ⚠ if the card isn't safe to format) for a minute.
            Image(nsImage: menuBarImage(status.menuBarBadge))
                .accessibilityLabel("Framelog")
        }
        .menuBarExtraStyle(.menu)
    }
}
