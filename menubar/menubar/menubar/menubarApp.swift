import SwiftUI

@main
struct menubarApp: App {
    @StateObject private var status = FramelogStatus()

    var body: some Scene {
        MenuBarExtra {
            ContentView()
                .environmentObject(status)
        } label: {
            // The dial in miniature: its ring fills during a run, then shows
            // a tick (or a warning if the card isn't safe) for a minute.
            Image(nsImage: menuBarImage(status.menuBarBadge))
                .accessibilityLabel(menuBarLabel(status.menuBarBadge))
        }
        .menuBarExtraStyle(.window)
    }
}
