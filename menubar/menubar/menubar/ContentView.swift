import SwiftUI

// The panel under the menu bar icon: the dial first, with cards, receipts and
// settings one level in.

enum PanelPage: Equatable {
    case home, settings, fileTypes
    indirect case upload(back: PanelPage)
    indirect case cards(back: PanelPage)
    indirect case receipt(CardInfo, back: PanelPage)
    indirect case libraryCheck(back: PanelPage)

    // How deep the page is, so moving in slides left and back slides right.
    var depth: Int {
        switch self {
        case .home: return 0
        case .settings: return 1
        case .cards(let back), .receipt(_, let back), .libraryCheck(let back),
            .upload(let back):
            return back.depth + 1
        case .fileTypes: return 2
        }
    }
}

// Tall enough for the main screen with a message above the buttons, so
// nothing moves or shrinks when one appears.
let panelSize = CGSize(width: 320, height: 610)

struct ContentView: View {
    @EnvironmentObject var status: FramelogStatus
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State var page: PanelPage = .home
    @State private var goingIn = true

    var body: some View {
        ZStack {
            switch page {
            case .home:
                HomePage(go: go).transition(slide)
            case .cards(let back):
                CardsPage(page: page, go: go) { go(back) }.transition(slide)
            case .receipt(let card, let back):
                ReceiptPage(card: card) { go(back) }.transition(slide)
            case .settings:
                SettingsPage(go: go).transition(slide)
            case .libraryCheck(let back):
                LibraryCheckPage { go(back) }.transition(slide)
            case .fileTypes:
                FileTypesPage { go(.settings) }.transition(slide)
            case .upload(let back):
                UploadPage(model: status.uploads) { go(back) }.transition(slide)
            }
        }
        .padding(EdgeInsets(top: 16, leading: 20, bottom: 16, trailing: 20))
        .frame(width: panelSize.width, height: panelSize.height)
        .clipped()
        .contentShape(Rectangle())
        .gesture(WindowDragGesture())  // drag it anywhere by an empty spot
    }

    private func go(_ next: PanelPage) {
        goingIn = next.depth > page.depth
        withAnimation(reduceMotion ? .linear(duration: 0.12) : .spring(duration: 0.35, bounce: 0.1)) {
            page = next
        }
    }

    private var slide: AnyTransition {
        if reduceMotion { return .opacity }
        return .asymmetric(
            insertion: .move(edge: goingIn ? .trailing : .leading).combined(with: .opacity),
            removal: .opacity)
    }
}

// MARK: - Main screen

struct HomePage: View {
    @EnvironmentObject var status: FramelogStatus
    var go: (PanelPage) -> Void

    var body: some View {
        // Re-evaluated once a minute so "yesterday" and verdict ages move on.
        TimelineView(.everyMinute) { time in
            content(makeHero(status.panel, now: max(time.date, Date())))
        }
    }

    private func content(_ hero: Hero) -> some View {
        VStack(spacing: 14) {
            DialView(kind: hero.kind, progress: status.panel.overall)
                .padding(.top, 10)
            VStack(spacing: 4) {
                Text(hero.title)
                    .font(.system(size: 21, weight: .semibold))
                    .lineLimit(2)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityAddTraits(.isHeader)
                Text(hero.subtitle)
                    .font(.system(size: 13.5))
                    .monospacedDigit()
                    .foregroundStyle(Color.panelMuted)
                    .lineLimit(4)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .multilineTextAlignment(.center)
            .frame(maxWidth: .infinity)

            if hero.kind == .working {
                progressDetails
            } else {
                let rows = makeRows(status.panel, hero: hero)
                if !rows.isEmpty {
                    RowBox {
                        ForEach(rows) { row($0) }
                        if status.panel.coreReachable && status.panel.uploadConfigured {
                            PhotoMapsRow(model: status.uploads) { go(.upload(back: .home)) }
                        }
                    }
                }
            }

            footer(hero)
                .frame(maxHeight: .infinity, alignment: .bottom)
        }
    }

    @ViewBuilder private var progressDetails: some View {
        let current = status.panel.activity
        let steps = makeSteps(phases: status.panel.phases, current: current?.phase ?? "")
        if !steps.isEmpty {
            HStack(spacing: 0) {
                ForEach(steps) { step in
                    VStack(spacing: 8) {
                        Circle()
                            .fill(stepColor(step.state))
                            .frame(width: 12, height: 12)
                            .background {
                                if step.state == .current {
                                    Circle().fill(Color.panelBlue.opacity(0.25)).padding(-5)
                                }
                            }
                        Text(step.label)
                            .font(.system(size: 12.5, weight: step.state == .current ? .semibold : .regular))
                            .foregroundStyle(step.state == .current ? Color.primary : .panelMuted)
                    }
                    .frame(maxWidth: .infinity)
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(step.label)
                    .accessibilityValue(
                        step.state == .done ? "done" : step.state == .current ? "in progress" : "waiting")
                }
            }
            .padding(.vertical, 14)
            .background(Color.panelBox, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        }
        if let file = current?.currentFile {
            Text(file)
                .font(.system(size: 12.5, design: .monospaced))
                .foregroundStyle(Color.panelMuted)
                .lineLimit(1)
                .truncationMode(.middle)
        }
    }

    private func stepColor(_ state: PanelStep.State) -> Color {
        switch state {
        case .done: return .primary.opacity(0.9)
        case .current: return .panelBlue
        case .next: return .primary.opacity(0.25)
        }
    }

    private func row(_ r: PanelRow) -> some View {
        Button {
            switch r.target {
            case .cards: go(.cards(back: .home))
            case .lastReceipt: openLastReceipt()
            case .settings: go(.settings)
            case .backupFolder: status.openBackupFolder()
            case .update: status.showUpdate()
            case .chooseDrive: status.chooseAndSetBackupDrive()
            case .none: break
            }
        } label: {
            HStack(spacing: 9) {
                Image(systemName: symbol(r.icon))
                    .font(.system(size: 14))
                    .frame(width: 20)
                    .foregroundStyle(r.tone == .normal ? Color.panelMuted : r.tone.color)
                    .accessibilityHidden(true)
                Text(r.label).lineLimit(1)
                Spacer(minLength: 8)
                Text(r.value).foregroundStyle(r.tone.color).monospacedDigit().lineLimit(1)
            }
            .font(.system(size: 14))
            .frame(minHeight: 42)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .allowsHitTesting(r.target != .none)
    }

    private func symbol(_ icon: RowIcon) -> String {
        switch icon {
        case .card: return "sdcard"
        case .mac: return "laptopcomputer"
        case .drive: return "externaldrive"
        case .update: return "arrow.down.circle"
        }
    }

    private func openLastReceipt() {
        guard let card = status.panel.lastCard else { return }
        go(.receipt(card, back: .home))
    }

    // MARK: Buttons

    private func footer(_ hero: Hero) -> some View {
        let s = status.panel
        let up = s.hasPolled && s.coreReachable
        let idle = up && !s.isPaused && s.activity == nil
        return VStack(spacing: 10) {
            if let note = status.note {
                Text(note)
                    .font(.system(size: 12.5))
                    .multilineTextAlignment(.center)
                    .lineLimit(3)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if let action = hero.action { mainButton(action) }
            VStack(spacing: 8) {
                HStack(spacing: 8) {
                    ToolButton(
                        label: "Import", symbol: "square.and.arrow.down", busy: status.isRunning(.ingest)
                    ) { status.run(.ingest) }
                    .disabled(!idle)
                    .tooltip("Imports photos you put in the inbox folder. Cards import on their own.")
                    ToolButton(label: "Sort exports", symbol: "folder", busy: status.isRunning(.outgest)) {
                        status.run(.outgest)
                    }
                    .disabled(!up || s.isPaused)
                    .tooltip("Moves finished exports in processed into folders by year and month")
                }
                HStack(spacing: 8) {
                    ToolButton(
                        label: s.isPaused ? "Resume" : "Pause",
                        symbol: s.isPaused ? "play" : "pause"
                    ) { status.togglePause() }
                    .disabled(!up || status.pauseToggleInFlight)
                    .tooltip(
                        s.isPaused
                            ? "Starts automatic imports and exports again"
                            : "Stops automatic imports and exports until you resume")
                    ToolButton(label: "Settings", symbol: "gearshape") { go(.settings) }
                        .tooltip("Backup drive, file types, recent cards and more")
                }
            }
        }
    }

    private func mainButton(_ action: HeroAction) -> some View {
        let busy: Bool
        var label = action.label
        switch action {
        case .installCore:
            busy = status.coreInstallState.isInProgress
            if busy { label = "Installing…" }
        case .restartCore:
            busy = status.coreRestartState.isInProgress
            if busy { label = "Restarting…" }
        case .retryBackup:
            busy = status.isRunning(.backup) || status.isRunning(.verify)
            if busy { label = "Backing up…" }
        case .checkCard:
            busy = status.isRunning(.verify)
            if busy { label = "Checking…" }
        case .ejectCard:
            busy = status.isEjecting
            label = busy ? "Ejecting…" : "Eject \(status.panel.lastCard?.volumeName ?? "card")"
        case .resume, .openReceipt, .openLibraryCheck: busy = false
        }
        let colors: (Color, Color)
        switch action {
        case .ejectCard: colors = (.panelGood, .onGood)
        case .openReceipt where status.panel.lastCard?.safeToFormat == true: colors = (.panelGood, .onGood)
        case .resume, .installCore: colors = (.panelBlue, .onBlue)
        default: colors = (.tintWarn, .onWarn)
        }
        return WideButton(label: label, tint: colors.0, textColor: colors.1) {
            switch action {
            case .openReceipt: openLastReceipt()
            case .openLibraryCheck: go(.libraryCheck(back: .home))
            default: status.perform(action)
            }
        }
        .disabled(busy)
    }
}
