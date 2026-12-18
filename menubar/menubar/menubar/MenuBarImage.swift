import AppKit

// What the menu bar item shows next to the Framelog icon.
enum MenuBarBadge: Equatable {
    case none
    case progress(Double?)  // nil = indeterminate
    case done
    case attention
}

// Builds the menu bar image: the icon alone, or the icon plus a small
// progress bar / done mark. MenuBarExtra's label only renders a single
// image or text (no ProgressView), so the bar is drawn into one template
// image — the system tints it for light/dark menu bars.
func menuBarImage(_ badge: MenuBarBadge) -> NSImage {
    let icon = NSImage(named: "MenuBarIcon") ?? NSImage()
    guard badge != .none else { return icon }

    let iconSize = NSSize(width: 16, height: 16)
    let gap: CGFloat = 4
    let barSize = NSSize(width: 28, height: 8)
    let markSize: CGFloat = 12
    let extra: CGFloat
    switch badge {
    case .progress: extra = barSize.width
    default: extra = 16  // symbol is a bit wider than its point size
    }
    let size = NSSize(width: iconSize.width + gap + extra, height: iconSize.height)

    let image = NSImage(size: size, flipped: false) { _ in
        icon.draw(in: NSRect(origin: .zero, size: iconSize))
        NSColor.black.set()
        let x = iconSize.width + gap

        switch badge {
        case .progress(let fraction):
            let outer = NSRect(
                x: x, y: (size.height - barSize.height) / 2,
                width: barSize.width, height: barSize.height)
            let outline = NSBezierPath(
                roundedRect: outer.insetBy(dx: 0.5, dy: 0.5),
                xRadius: barSize.height / 2, yRadius: barSize.height / 2)
            outline.lineWidth = 1
            outline.stroke()

            let inner = outer.insetBy(dx: 2, dy: 2)
            if let fraction {
                let f = min(1, max(0, fraction))
                guard f > 0 else { break }
                // Never thinner than a dot, so "just started" is visible.
                var fill = inner
                fill.size.width = max(inner.height, inner.width * f)
                NSBezierPath(
                    roundedRect: fill, xRadius: inner.height / 2, yRadius: inner.height / 2
                ).fill()
            } else {
                // Unknown total (backup): faint full fill reads as "working".
                NSColor.black.withAlphaComponent(0.35).set()
                NSBezierPath(
                    roundedRect: inner, xRadius: inner.height / 2, yRadius: inner.height / 2
                ).fill()
            }
        case .done, .attention:
            let name = badge == .done ? "checkmark.circle.fill" : "exclamationmark.triangle.fill"
            let config = NSImage.SymbolConfiguration(pointSize: markSize, weight: .semibold)
            if let mark = NSImage(systemSymbolName: name, accessibilityDescription: nil)?
                .withSymbolConfiguration(config)
            {
                let ms = mark.size
                mark.draw(
                    in: NSRect(
                        x: x, y: (size.height - ms.height) / 2, width: ms.width, height: ms.height))
            }
        case .none:
            break
        }
        return true
    }
    image.isTemplate = true
    return image
}
