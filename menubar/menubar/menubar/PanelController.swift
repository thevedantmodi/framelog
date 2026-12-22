import AppKit
import Combine
import SwiftUI

// The menu bar icon and the panel it opens. MenuBarExtra can't be used: it
// always closes its window on a click elsewhere, and this panel can stay open.

// Settings → Keep panel open. On unless the user turned it off.
nonisolated let keepPanelOpenKey = "keepPanelOpen"

final class AppDelegate: NSObject, NSApplicationDelegate {
    private var controller: PanelController?

    func applicationDidFinishLaunching(_ notification: Notification) {
        controller = PanelController(status: FramelogStatus())
    }
}

final class PanelController: NSObject, NSWindowDelegate {
    private let status: FramelogStatus
    private let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    let panel = FloatingPanel(
        contentRect: NSRect(origin: .zero, size: panelSize), styleMask: [.borderless, .nonactivatingPanel],
        backing: .buffered, defer: true)
    private var badge: AnyCancellable?
    private var closedByClickAway = Date.distantPast

    init(status: FramelogStatus) {
        self.status = status
        super.init()
        UserDefaults.standard.register(defaults: [keepPanelOpenKey: true])
        setUpPanel()
        item.button?.target = self
        item.button?.action = #selector(iconClicked)
        item.button?.sendAction(on: [.leftMouseDown, .rightMouseDown])
        // The dial in miniature: its ring fills during a run, then shows
        // a tick (or a warning if the card isn't safe) for a minute.
        badge = status.$menuBarBadge.removeDuplicates().sink { [weak self] badge in
            self?.item.button?.image = menuBarImage(badge)
            self?.item.button?.setAccessibilityLabel(menuBarLabel(badge))
        }
    }

    private func setUpPanel() {
        let content = FirstClickHostingView(rootView: ContentView().environmentObject(status))
        content.frame = NSRect(origin: .zero, size: panelSize)
        // The system's own Liquid Glass, as on macOS's menu bar panels.
        let glass = NSGlassEffectView(frame: content.frame)
        glass.cornerRadius = 16
        glass.contentView = content
        // Without this clip the window's shadow has square corners.
        let clip = NSView(frame: content.frame)
        clip.wantsLayer = true
        clip.layer?.cornerRadius = 16
        clip.layer?.masksToBounds = true
        clip.addSubview(glass)

        panel.contentView = clip
        panel.setContentSize(panelSize)
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.level = .floating
        panel.hidesOnDeactivate = false
        panel.isReleasedWhenClosed = false
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        // A menu bar app is rarely the active app, and macOS hides the
        // tooltips of inactive ones unless the window asks for them.
        panel.allowsToolTipsWhenApplicationIsInactive = true
        panel.title = "Framelog"
        panel.delegate = self
    }

    @objc private func iconClicked() {
        if panel.isVisible { return hide() }
        // The same click may just have closed the panel by taking its focus.
        guard Date().timeIntervalSince(closedByClickAway) > 0.2 else { return }
        show()
    }

    func show() {
        if let icon = item.button?.window, let screen = icon.screen ?? NSScreen.main {
            panel.setFrameOrigin(
                panelOrigin(icon: icon.frame, screen: screen.visibleFrame, size: panel.frame.size))
        }
        panel.makeKeyAndOrderFront(nil)
        status.panelOpened(true)
    }

    func hide() {
        panel.orderOut(nil)
        status.panelOpened(false)
    }

    func windowDidResignKey(_ notification: Notification) {
        guard panel.isVisible, !UserDefaults.standard.bool(forKey: keepPanelOpenKey) else { return }
        closedByClickAway = Date()
        hide()
    }
}

// Centred under the icon, kept inside the screen.
nonisolated func panelOrigin(icon: NSRect, screen: NSRect, size: NSSize) -> NSPoint {
    let margin: CGFloat = 8
    let x = min(max(icon.midX - size.width / 2, screen.minX + margin), screen.maxX - size.width - margin)
    return NSPoint(x: x, y: max(min(icon.minY, screen.maxY) - size.height - 6, screen.minY))
}

final class FloatingPanel: NSPanel {
    override var canBecomeKey: Bool { true }  // borderless windows can't by default

    // Esc on the main screen; inner pages use it to go back.
    override func cancelOperation(_ sender: Any?) { (delegate as? PanelController)?.hide() }
}

// A button works on the first click even when another app has the focus.
private final class FirstClickHostingView<Content: View>: NSHostingView<Content> {
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
}
