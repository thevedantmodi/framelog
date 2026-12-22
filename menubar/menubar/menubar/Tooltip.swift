import AppKit
import SwiftUI

// Tooltips for the panel. The system's own (`.help`) show late or not at all
// there, because the panel doesn't make Framelog the active app. These track
// the pointer whatever app is active.
extension View {
    func tooltip(_ text: String) -> some View {
        overlay { TooltipArea(text: text) }.accessibilityHint(text)
    }
}

private struct TooltipArea: NSViewRepresentable {
    var text: String

    func makeNSView(context: Context) -> TooltipTracker { TooltipTracker() }
    func updateNSView(_ view: TooltipTracker, context: Context) { view.text = text }
    static func dismantleNSView(_ view: TooltipTracker, coordinator: ()) { view.hide() }
}

final class TooltipTracker: NSView {
    var text = "" { didSet { if text != oldValue { hide() } } }
    private var pending: Task<Void, Never>?
    private var bubble: NSPanel?
    private var clicks: Any?

    override init(frame: NSRect) {
        super.init(frame: frame)
        addTrackingArea(
            NSTrackingArea(
                rect: .zero, options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect], owner: self))
    }
    required init?(coder: NSCoder) { fatalError("not used") }

    override func hitTest(_ point: NSPoint) -> NSView? { nil }  // clicks go to the button

    override func mouseEntered(with event: NSEvent) {
        hide()
        pending = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(600))
            if !Task.isCancelled { self?.show() }
        }
    }
    override func mouseExited(with event: NSEvent) { hide() }

    func hide() {
        pending?.cancel()
        if let clicks { NSEvent.removeMonitor(clicks) }
        clicks = nil
        if let bubble { bubble.parent?.removeChildWindow(bubble) }
        bubble?.orderOut(nil)
        bubble = nil
    }

    private func show() {
        guard let window, window.isVisible, let screen = window.screen ?? NSScreen.main else { return }
        let label = NSTextField(wrappingLabelWithString: text)
        label.font = .systemFont(ofSize: 11.5)
        label.alignment = .center
        label.isSelectable = false
        label.preferredMaxLayoutWidth = 240
        let fit = label.fittingSize
        let size = NSSize(width: ceil(fit.width) + 16, height: ceil(fit.height) + 10)
        label.frame = NSRect(x: 8, y: 5, width: ceil(fit.width), height: ceil(fit.height))

        let background = NSVisualEffectView(frame: NSRect(origin: .zero, size: size))
        background.material = .toolTip
        background.state = .active
        background.wantsLayer = true
        background.layer?.cornerRadius = 7
        background.layer?.masksToBounds = true
        background.addSubview(label)

        let bubble = NSPanel(
            contentRect: background.frame, styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered, defer: false)
        bubble.isReleasedWhenClosed = false
        bubble.isOpaque = false
        bubble.backgroundColor = .clear
        bubble.hasShadow = true
        bubble.ignoresMouseEvents = true
        bubble.appearance = window.effectiveAppearance
        bubble.contentView = background
        let button = window.convertToScreen(convert(bounds, to: nil))
        bubble.setFrameOrigin(tooltipOrigin(under: button, screen: screen.visibleFrame, size: size))
        // A child window moves and closes with the panel.
        window.addChildWindow(bubble, ordered: .above)
        self.bubble = bubble
        clicks = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .keyDown]) {
            [weak self] event in
            self?.hide()
            return event
        }
    }
}

// Centred under the button, or above it at the bottom of the screen.
nonisolated func tooltipOrigin(under button: NSRect, screen: NSRect, size: NSSize) -> NSPoint {
    let x = max(min(button.midX - size.width / 2, screen.maxX - size.width - 4), screen.minX + 4)
    let below = button.minY - size.height - 6
    return NSPoint(x: x, y: below >= screen.minY ? below : button.maxY + 6)
}
