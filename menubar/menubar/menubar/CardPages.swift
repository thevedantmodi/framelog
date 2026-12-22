import SwiftUI

// Recent cards, and one card's receipt.

struct CardsPage: View {
    @EnvironmentObject var status: FramelogStatus
    var page: PanelPage
    var go: (PanelPage) -> Void
    var back: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            PageHeader(title: "Recent cards", back: back)
            if cards.isEmpty {
                Text("Cards show up here after their first check.")
                    .font(.system(size: 14))
                    .foregroundStyle(Color.panelMuted)
                Spacer()
            } else {
                ScrollView {
                    RowBox { ForEach(cards, id: \.id) { row($0) } }
                }
                .scrollBounceBehavior(.basedOnSize)
            }
            if let note = status.note {
                Text(note).font(.system(size: 12.5)).frame(maxWidth: .infinity)
            }
            WideButton(label: status.isRunning(.verify) ? "Checking…" : "Check inserted card") {
                status.run(.verify)
            }
            .disabled(status.isRunning(.verify) || !status.panel.coreReachable)
            .tooltip("Reads every file on the card again and compares every copy")
        }
    }

    private var cards: [CardInfo] {
        status.cardHistory.isEmpty ? status.panel.lastCard.map { [$0] } ?? [] : status.cardHistory
    }

    // Going back from the receipt returns here.
    private func open(_ c: CardInfo) { go(.receipt(c, back: page)) }

    private func row(_ c: CardInfo) -> some View {
        Button {
            open(c)
        } label: {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text(c.volumeName).font(.system(size: 14.5, weight: .semibold)).lineLimit(1)
                    Text(cardListSubtitle(c)).foregroundStyle(Color.panelMuted)
                    Text(verdictText(c)).foregroundStyle(c.safeToFormat ? Color.panelGood : .panelWarn)
                }
                .font(.system(size: 12.5))
                Spacer()
                Chevron()
            }
            .padding(.vertical, 9)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}

struct ReceiptPage: View {
    @EnvironmentObject var status: FramelogStatus
    var card: CardInfo
    var back: () -> Void
    @State private var onlyProblems = false
    @State private var openFile: String?

    private var receipt: ReceiptInfo? { status.receipts[card.id] }
    private var drive: String { status.panel.driveName }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            PageHeader(title: card.volumeName, back: back)
            ScrollView {
                // Lazy: a full card has thousands of files.
                LazyVStack(alignment: .leading, spacing: 0) {
                    summary
                    fileList
                }
            }
            .scrollBounceBehavior(.basedOnSize)
            if let note = status.note {
                Text(note).font(.system(size: 12.5)).frame(maxWidth: .infinity)
            }
            if card.reportPath != nil {
                WideButton(label: "Save a copy") { status.saveReceiptCopy(card) }
            }
        }
        .onAppear { status.loadReceipt(card.id) }
    }

    // MARK: Verdict and facts

    private var verdictColor: Color { card.safeToFormat ? .panelGood : .panelWarn }

    private var summary: some View {
        VStack(alignment: .leading, spacing: 13) {
            HStack(spacing: 10) {
                Image(systemName: card.safeToFormat ? "checkmark" : "exclamationmark.triangle")
                    .font(.system(size: 18, weight: .semibold))
                    .frame(width: 24)
                    .foregroundStyle(verdictColor)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 1) {
                    Text(verdictText(card)).font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(verdictColor)
                    Text(checkedText(card)).font(.system(size: 12.5)).foregroundStyle(Color.panelMuted)
                }
            }

            HStack(spacing: 8) {
                tile("This Mac", "laptopcomputer", receipt?.libraryVerified)
                switch card.backupState {
                case "not_configured": tile("Backup", "externaldrive", nil, instead: "Not set up")
                case "drive_missing": tile(drive, "externaldrive", nil, instead: "Not connected")
                default: tile(drive, "externaldrive", receipt?.backupVerified)
                }
            }

            ForEach(card.problems, id: \.self) { problem in
                Text(problem)
                    .font(.system(size: 12.5))
                    .foregroundStyle(Color.panelWarn)
                    .fixedSize(horizontal: false, vertical: true)
            }

            LazyVGrid(
                columns: [GridItem(.flexible(), alignment: .topLeading), GridItem(.flexible(), alignment: .topLeading)],
                alignment: .leading, spacing: 9
            ) {
                fact("Size", byteString(card.bytesTotal))
                if !card.cameraModels.isEmpty { fact("Camera", card.cameraModels) }
                if !card.fileTypes.isEmpty { fact("Contents", card.fileTypes.replacingOccurrences(of: " · ", with: ", ")) }
                if let shot = shotText(card) { fact("Shot", shot) }
                fact("New to library", card.filesNew.formatted())
                fact(
                    "Checked",
                    card.filesReused > 0
                        ? "\(card.filesReused.formatted()) unchanged since last time, the rest byte for byte"
                        : "Byte for byte")
            }

            Line().stroke(style: StrokeStyle(lineWidth: 1.5, dash: [5, 4]))
                .foregroundStyle(.tertiary)
                .frame(height: 1.5)
                .accessibilityHidden(true)
        }
        .padding(.bottom, 12)
    }

    private func tile(_ label: String, _ symbol: String, _ n: Int?, instead: String? = nil) -> some View {
        let good = (n ?? -1) >= card.filesTotal
        let color: Color =
            n == nil ? (instead == "Not connected" ? .panelWarn : .panelMuted) : good ? .panelGood : .panelWarn
        return VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Image(systemName: symbol).accessibilityHidden(true)
                Text(label).lineLimit(1)
            }
            .font(.system(size: 12.5))
            .foregroundStyle(Color.panelMuted)
            Text(n.map { countText($0, of: card.filesTotal) } ?? instead ?? "…")
                .font(.system(size: 14, weight: .semibold))
                .monospacedDigit()
                .lineLimit(1)
                .minimumScaleFactor(0.75)
            Capsule().fill(color).frame(height: 4)
        }
        .padding(EdgeInsets(top: 9, leading: 11, bottom: 11, trailing: 11))
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.panelBox, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .accessibilityElement(children: .combine)
    }

    private func fact(_ label: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 1) {
            Text(label).font(.system(size: 11.5)).foregroundStyle(Color.panelMuted)
            Text(value).font(.system(size: 13.5)).fixedSize(horizontal: false, vertical: true)
        }
        .accessibilityElement(children: .combine)
    }

    // MARK: Files

    @ViewBuilder private var fileList: some View {
        if let receipt {
            Picker("Files", selection: $onlyProblems) {
                Text("All \(receipt.files.count.formatted())").tag(false)
                Text(plural(receipt.problems.count, "problem", "problems")).tag(true)
            }
            .pickerStyle(.segmented)
            .buttonSizing(.flexible)
            .labelsHidden()
            .controlSize(.large)
            .padding(.bottom, 4)
            let files = onlyProblems ? receipt.problems : receipt.files
            if files.isEmpty {
                Text(
                    card.backupState == "drive_missing"
                        ? "Every file is on this Mac, but \(drive) wasn’t connected."
                        : "Every file matched."
                )
                .font(.system(size: 13))
                .foregroundStyle(Color.panelMuted)
                .padding(.vertical, 12)
            }
            ForEach(files, id: \.path) { file($0) }
        } else if status.receiptsUnavailable.contains(card.id) {
            Text("The file list isn’t available. The saved copy has it.")
                .font(.system(size: 13))
                .foregroundStyle(Color.panelMuted)
        } else {
            ProgressView().controlSize(.small).frame(maxWidth: .infinity).padding()
        }
    }

    private func file(_ f: ReceiptFile) -> some View {
        let open = f.isProblem || openFile == f.path
        let ignored = f.state == "ignored"
        return Button {
            openFile = openFile == f.path ? nil : f.path
        } label: {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 8) {
                    Image(systemName: f.isProblem ? "exclamationmark" : ignored ? "minus" : "checkmark")
                        .font(.system(size: 10.5, weight: .bold))
                        .foregroundStyle(f.isProblem ? Color.panelWarn : ignored ? .panelMuted : .panelGood)
                        .frame(width: 14)
                        .accessibilityLabel(f.isProblem ? "Problem" : ignored ? "Skipped" : "Verified")
                    Text(f.name).font(.system(size: 12.5, design: .monospaced)).lineLimit(1)
                    Spacer(minLength: 6)
                    Text(byteString(f.size)).foregroundStyle(Color.panelMuted).monospacedDigit()
                }
                if open {
                    Text(fileExplanation(f, driveName: drive))
                        .foregroundStyle(f.isProblem ? Color.panelWarn : .panelMuted)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.leading, 22)
                }
            }
            .font(.system(size: 12.5))
            .padding(.vertical, 8)
            .contentShape(Rectangle())
            .overlay(alignment: .bottom) { Rectangle().fill(.separator).frame(height: 1) }
        }
        .buttonStyle(.plain)
    }
}

private struct Line: Shape {
    func path(in rect: CGRect) -> Path {
        Path { p in
            p.move(to: CGPoint(x: rect.minX, y: rect.midY))
            p.addLine(to: CGPoint(x: rect.maxX, y: rect.midY))
        }
    }
}
