import SwiftUI

// The app icon, alive: a ring that fills with the run's progress around an
// aperture whose blades open, close and turn while Framelog works.

// Six blades meeting around an opening of radius `opening`, drawn in a circle
// that fills the rect. The menu bar icon uses the same shape.
struct ApertureBlades: Shape {
    var opening: Double  // 0...1 of the radius
    var turn: Double  // radians

    var animatableData: AnimatablePair<Double, Double> {
        get { AnimatablePair(opening, turn) }
        set { (opening, turn) = (newValue.first, newValue.second) }
    }

    func path(in rect: CGRect) -> Path {
        let radius = min(rect.width, rect.height) / 2
        let r = radius * min(max(opening, 0), 0.95)
        let toRim = (radius * radius - r * r).squareRoot()
        let toNextBlade = r / 3.0.squareRoot()
        var path = Path()
        for k in 0..<6 {
            let a = Double(k) * .pi / 3 + turn
            let mid = CGPoint(x: rect.midX + r * cos(a), y: rect.midY + r * sin(a))
            let along = CGVector(dx: -sin(a), dy: cos(a))
            path.move(to: CGPoint(x: mid.x - along.dx * toNextBlade, y: mid.y - along.dy * toNextBlade))
            path.addLine(to: CGPoint(x: mid.x + along.dx * toRim, y: mid.y + along.dy * toRim))
        }
        return path
    }
}

private struct CheckShape: Shape {
    func path(in rect: CGRect) -> Path {
        Path { p in
            p.move(to: CGPoint(x: rect.minX, y: rect.minY + rect.height * 0.55))
            p.addLine(to: CGPoint(x: rect.minX + rect.width * 0.33, y: rect.maxY))
            p.addLine(to: CGPoint(x: rect.maxX, y: rect.minY))
        }
    }
}

struct DialView: View {
    var kind: HeroKind
    var progress: Double?  // whole run, while working; nil = unknown
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var workingSince = Date()

    private var isWorking: Bool { kind == .working }

    var body: some View {
        TimelineView(.animation(minimumInterval: 1 / 30, paused: !isWorking || reduceMotion)) { time in
            let t = isWorking && !reduceMotion ? max(0, time.date.timeIntervalSince(workingSince)) : 0
            ZStack {
                ring(t)
                Circle().stroke(bladeColor, lineWidth: 5).padding(28)
                ApertureBlades(opening: opening(t), turn: t * 0.3)
                    .stroke(bladeColor, style: StrokeStyle(lineWidth: 5, lineCap: .round, lineJoin: .round))
                    .padding(28)
                    .opacity(mark == nil ? 1 : 0)
                mark
            }
        }
        .frame(width: 176, height: 176)
        .animation(reduceMotion ? nil : .spring(duration: 0.6, bounce: 0.25), value: kind)
        .onChange(of: isWorking) { _, now in if now { workingSince = Date() } }
        .accessibilityHidden(true)  // the headline says the same in words
    }

    private func ring(_ t: Double) -> some View {
        let line = StrokeStyle(lineWidth: 7, lineCap: .round)
        return ZStack {
            Circle().stroke(Color.primary.opacity(0.13), lineWidth: 7)
            switch kind {
            case .working:
                if let progress {
                    Circle().trim(from: 0, to: max(0.01, min(1, progress)))
                        .stroke(Color.panelBlue, style: line)
                        .rotationEffect(.degrees(-90))
                        .animation(reduceMotion ? nil : .easeOut(duration: 0.8), value: progress)
                } else {
                    Circle().trim(from: 0, to: 0.22)
                        .stroke(Color.panelBlue, style: line)
                        .rotationEffect(.radians(t * 2.4 - .pi / 2))
                }
            case .found:
                Circle().trim(from: 0, to: 0.02).stroke(Color.panelBlue, style: line)
                    .rotationEffect(.degrees(-90))
            case .safe:
                Circle().stroke(Color.dialGood, style: line)
            case .attention:
                Circle().stroke(Color.dialWarn, style: line)
            case .stopped, .notInstalled:
                Circle().stroke(
                    Color.dialWarn, style: StrokeStyle(lineWidth: 7, lineCap: .round, dash: [40, 38]))
            case .connecting, .paused, .ready:
                EmptyView()
            }
        }
        .padding(3.5)
    }

    // Breathes slowly while working; otherwise rests half open, or nearly
    // closed when a card has just been found.
    private func opening(_ t: Double) -> Double {
        switch kind {
        case .working: return 0.36 + 0.24 * sin(t * 1.1)
        case .found: return 0.18
        default: return 0.36
        }
    }

    private var bladeColor: Color {
        switch kind {
        case .paused, .stopped, .notInstalled, .connecting: return .primary.opacity(0.4)
        default: return .primary.opacity(0.9)
        }
    }

    private var mark: AnyView? {
        let line = StrokeStyle(lineWidth: 9, lineCap: .round, lineJoin: .round)
        switch kind {
        case .safe:
            return AnyView(
                CheckShape().stroke(Color.dialGood, style: line).frame(width: 60, height: 40)
                    .transition(.scale.combined(with: .opacity)))
        case .attention, .stopped, .notInstalled:
            return AnyView(
                VStack(spacing: 10) {
                    Capsule().frame(width: 9, height: 45)
                    Circle().frame(width: 10, height: 10)
                }
                .foregroundStyle(Color.dialWarn)
                .transition(.scale.combined(with: .opacity)))
        case .paused:
            return AnyView(
                HStack(spacing: 18) {
                    Capsule().frame(width: 10, height: 52)
                    Capsule().frame(width: 10, height: 52)
                }
                .foregroundStyle(.secondary)
                .transition(.scale.combined(with: .opacity)))
        case .connecting, .ready, .found, .working:
            return nil
        }
    }
}
