import AppKit
import SwiftUI

// What the menu bar icon says.
enum MenuBarBadge: Equatable {
    case none
    case progress(Double?)  // nil = unknown length
    case done
    case attention
    case paused
}

// Draws the menu bar icon: a small version of the panel's dial. A template
// image, so macOS tints it for light and dark menu bars.
func menuBarImage(_ badge: MenuBarBadge) -> NSImage {
    let size = NSSize(width: 18, height: 18)
    // Flipped to match SwiftUI paths and clockwise progress from the top.
    let image = NSImage(size: size, flipped: true) { rect in
        guard let context = NSGraphicsContext.current?.cgContext else { return false }
        let circle = rect.insetBy(dx: 1.5, dy: 1.5)
        let centre = CGPoint(x: rect.midX, y: rect.midY)

        func stroke(_ path: CGPath, width: CGFloat, alpha: CGFloat = 1) {
            context.setStrokeColor(NSColor.black.withAlphaComponent(alpha).cgColor)
            context.setLineWidth(width)
            context.setLineCap(.round)
            context.setLineJoin(.round)
            context.addPath(path)
            context.strokePath()
        }
        func lines(_ groups: [[CGPoint]]) -> CGPath {
            let p = CGMutablePath()
            for points in groups { p.addLines(between: points.map { CGPoint(x: centre.x + $0.x, y: centre.y + $0.y) }) }
            return p
        }

        if case .progress(let fraction) = badge {
            stroke(CGPath(ellipseIn: circle, transform: nil), width: 2, alpha: 0.3)
            // Never less than a dot; unknown length shows a quarter.
            let f = min(1, max(0.03, fraction ?? 0.25))
            let arc = CGMutablePath()
            arc.addArc(
                center: centre, radius: circle.width / 2, startAngle: -.pi / 2,
                endAngle: -.pi / 2 + 2 * .pi * f, clockwise: false)
            stroke(arc, width: 2)
        } else {
            stroke(
                CGPath(ellipseIn: circle, transform: nil), width: 1.5, alpha: badge == .paused ? 0.6 : 1)
        }

        switch badge {
        case .none, .progress:
            let blades = ApertureBlades(opening: 0.42, turn: 0).path(in: circle.insetBy(dx: 1.6, dy: 1.6))
            stroke(blades.cgPath, width: 1.1)
        case .done:
            stroke(lines([[CGPoint(x: -3.4, y: 0.3), CGPoint(x: -1, y: 2.8), CGPoint(x: 3.6, y: -2.5)]]), width: 1.8)
        case .attention:
            stroke(lines([[CGPoint(x: 0, y: -3.8), CGPoint(x: 0, y: 0.8)]]), width: 1.9)
            stroke(lines([[CGPoint(x: 0, y: 3.7), CGPoint(x: 0, y: 3.75)]]), width: 2.1)
        case .paused:
            stroke(
                lines([
                    [CGPoint(x: -2.1, y: -2.9), CGPoint(x: -2.1, y: 2.9)],
                    [CGPoint(x: 2.1, y: -2.9), CGPoint(x: 2.1, y: 2.9)],
                ]), width: 1.8, alpha: 0.6)
        }
        return true
    }
    image.isTemplate = true
    return image
}

func menuBarLabel(_ badge: MenuBarBadge) -> String {
    switch badge {
    case .none: return "Framelog"
    case .progress(let f?): return "Framelog, \(Int((f * 100).rounded())) percent done"
    case .progress: return "Framelog, working"
    case .done: return "Framelog, finished"
    case .attention: return "Framelog, needs you"
    case .paused: return "Framelog, paused"
    }
}
