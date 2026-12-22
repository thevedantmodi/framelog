import SwiftUI

@main
struct menubarApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate

    // The icon and panel are PanelController's. An app needs some scene, and
    // this one never opens a window; it keeps the standard menu, which is what
    // makes copy and paste work in the app's text fields.
    var body: some Scene {
        Settings { EmptyView() }
            .commands { CommandGroup(replacing: .appSettings) {} }
    }
}
