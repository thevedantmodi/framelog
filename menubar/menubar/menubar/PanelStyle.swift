import AppKit
import SwiftUI

// Colours and Liquid Glass controls shared by the panel's pages. Every colour
// has a light and a dark value, so the panel follows the macOS setting.

extension Color {
    fileprivate init(light: UInt32, dark: UInt32) {
        func ns(_ hex: UInt32) -> NSColor {
            NSColor(
                srgbRed: CGFloat(hex >> 16 & 0xff) / 255, green: CGFloat(hex >> 8 & 0xff) / 255,
                blue: CGFloat(hex & 0xff) / 255, alpha: 1)
        }
        self.init(
            nsColor: NSColor(name: nil) { appearance in
                appearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? ns(dark) : ns(light)
            })
    }

    // Text and icons: dark enough on the light panel to stay readable.
    static let panelGood = Color(light: 0x0b6b45, dark: 0x7fe0b0)
    static let panelWarn = Color(light: 0x824a00, dark: 0xffc65c)
    static let panelBlue = Color(light: 0x1f62d0, dark: 0x6ea8ff)
    static let panelMuted = Color(light: 0x4d5768, dark: 0xb8c1d1)
    // The dial's ring and marks.
    static let dialGood = Color(light: 0x12875a, dark: 0x7fe0b0)
    static let dialWarn = Color(light: 0xb56200, dark: 0xffc65c)
    // Main buttons: background and the text on it.
    static let tintWarn = Color(light: 0xffbe3d, dark: 0xffc65c)
    static let onGood = Color(light: 0xffffff, dark: 0x0c2419)
    static let onWarn = Color(light: 0x2a1c00, dark: 0x2a1c00)
    static let onBlue = Color(light: 0xffffff, dark: 0x0b1c38)
    // Lists stay plain so they're easy to read; only controls are glass.
    static let panelBox = Color.primary.opacity(0.06)
}

extension RowTone {
    var color: Color {
        switch self {
        case .normal: return .primary
        case .muted: return .panelMuted
        case .good: return .panelGood
        case .warning: return .panelWarn
        }
    }
}

// A Liquid Glass button that gives a little when pressed.
// Don't group these in a GlassEffectContainer: inside one, scaleEffect slides
// the button down and to the right instead of shrinking it in place.
struct GlassButtonStyle<S: Shape>: ButtonStyle {
    var shape: S
    var tint: Color?
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        let pressed = configuration.isPressed
        configuration.label
            .opacity(isEnabled ? 1 : 0.4)
            .contentShape(shape)
            .glassEffect(tint.map { .regular.tint($0).interactive() } ?? .regular.interactive(), in: shape)
            .brightness(pressed && reduceMotion ? -0.08 : 0)
            .scaleEffect(pressed && !reduceMotion ? 0.94 : 1)
            .animation(.spring(duration: 0.3, bounce: 0.5), value: pressed)
    }
}

// The full-width button above the tools.
struct WideButton: View {
    var label: String
    var tint: Color?
    var textColor: Color = .primary
    var action: () -> Void
    // macOS takes the tint away in an inactive window, so the text that was
    // chosen to sit on it has to change too.
    @Environment(\.appearsActive) private var appearsActive

    var body: some View {
        Button(action: action) {
            Text(label)
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(appearsActive ? textColor : .primary)
                .frame(maxWidth: .infinity, minHeight: 44)
        }
        .buttonStyle(GlassButtonStyle(shape: Capsule(), tint: tint))
    }
}

struct ToolButton: View {
    var label: String
    var symbol: String
    var busy = false
    var action: () -> Void

    var body: some View {
        Button(action: action) {
            VStack(spacing: 4) {
                Group {
                    if busy {
                        ProgressView().controlSize(.small)
                    } else {
                        Image(systemName: symbol).font(.system(size: 15, weight: .medium))
                    }
                }
                .frame(height: 18)
                Text(label).font(.system(size: 12)).fixedSize()
            }
            .padding(.horizontal, 5)  // longer labels get wider buttons
            .frame(maxWidth: .infinity, minHeight: 52)
        }
        .buttonStyle(GlassButtonStyle(shape: RoundedRectangle(cornerRadius: 16, style: .continuous)))
        .disabled(busy)
    }
}

// Back button and title at the top of every inner page.
struct PageHeader: View {
    var title: String
    var back: () -> Void

    var body: some View {
        HStack(spacing: 10) {
            Button(action: back) {
                Image(systemName: "chevron.left")
                    .font(.system(size: 14, weight: .semibold))
                    .frame(width: 36, height: 36)
            }
            .buttonStyle(GlassButtonStyle(shape: Circle()))
            .keyboardShortcut(.cancelAction)
            .accessibilityLabel("Back")
            Text(title)
                .font(.system(size: 20, weight: .semibold))
                .lineLimit(1)
                .accessibilityAddTraits(.isHeader)
            Spacer(minLength: 0)
        }
    }
}

// A rounded group of rows with hairlines between them.
struct RowBox<Content: View>: View {
    @ViewBuilder var content: Content

    var body: some View {
        VStack(spacing: 0) {
            Group(subviews: content) { rows in
                ForEach(rows) { row in
                    if row.id != rows.first?.id { Divider() }
                    row
                }
            }
        }
        .padding(.horizontal, 14)
        .background(Color.panelBox, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }
}

// One tappable line: label on the left, value on the right.
struct LinkRow: View {
    var label: String
    var value = ""
    var chevron = true
    var action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 8) {
                Text(label)
                Spacer(minLength: 8)
                Text(value).foregroundStyle(Color.panelMuted).lineLimit(1)
                if chevron { Chevron() }
            }
            .font(.system(size: 14))
            .frame(minHeight: 40)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}

struct Chevron: View {
    var body: some View {
        Image(systemName: "chevron.right")
            .font(.system(size: 11, weight: .semibold))
            .foregroundStyle(Color.panelMuted)
            .accessibilityHidden(true)
    }
}
