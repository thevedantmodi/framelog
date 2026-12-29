import SwiftUI

struct SettingsPage: View {
    @EnvironmentObject var status: FramelogStatus
    var go: (PanelPage) -> Void
    @AppStorage(keepPanelOpenKey) private var keepPanelOpen = true
    @AppStorage(checkForUpdatesKey) private var checkForUpdates = true

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            PageHeader(title: "Settings") { go(.home) }
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    ForEach(status.warnings, id: \.self) { warning in
                        Label(warning, systemImage: "exclamationmark.triangle")
                            .font(.system(size: 12.5))
                            .foregroundStyle(Color.panelWarn)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    if let version = status.panel.updateVersion {
                        RowBox {
                            LinkRow(label: "Framelog \(version) is out", value: "Update") { status.showUpdate() }
                        }
                    }
                    RowBox {
                        LinkRow(label: "Upload to Photo Maps") { go(.upload(back: .settings)) }
                            .disabled(!status.panel.coreReachable)
                        LinkRow(label: "Recent cards") { go(.cards(back: .settings)) }
                        LinkRow(
                            label: "Backup drive",
                            value: status.panel.backupConfigured ? status.panel.driveName : "Not set up"
                        ) { status.chooseAndSetBackupDrive() }
                        if let check = status.panel.libraryCheck {
                            LinkRow(label: "Library check", value: libraryCheckValue(check)) {
                                go(.libraryCheck(back: .settings))
                            }
                        }
                        if !status.fileTypes.isEmpty {
                            LinkRow(
                                label: "File types",
                                value: "\(status.fileTypes.filter(\.enabled).count) on"
                            ) { go(.fileTypes) }
                        }
                        Toggle(
                            status.loginItemLabel,
                            isOn: Binding(
                                get: { status.loginItemIsOn }, set: { _ in status.toggleLoginItem() })
                        )
                        .toggleStyle(PanelSwitchStyle())
                        .disabled(!status.loginItemIsEnabled)
                        Toggle("Keep panel open", isOn: $keepPanelOpen)
                            .toggleStyle(PanelSwitchStyle())
                            .tooltip("Stays on top until you click the menu bar icon or press Esc")
                        Toggle("Tell me about updates", isOn: $checkForUpdates)
                            .toggleStyle(PanelSwitchStyle())
                            .tooltip("Asks GitHub once a day which version is the newest")
                            .onChange(of: checkForUpdates) { status.checkForUpdate() }
                        LinkRow(label: "Remove photos") { status.choosePhotosToRemove() }
                            .disabled(!status.panel.coreReachable || status.isRemoving)
                        LinkRow(label: "Git remote", value: status.hasGitRemote ? "Set" : "Not set") {
                            status.configureGitRemote()
                        }
                    }
                    RowBox {
                        LinkRow(label: "Open log") { status.openLogFile() }
                        LinkRow(label: "Receipts folder") { status.openReportsFolder() }
                        LinkRow(label: "Run setup") { status.runSetup() }
                        LinkRow(
                            label: status.coreRestartState.label,
                            value: status.panel.coreReachable ? "Running" : "Stopped", chevron: false
                        ) { status.restartCore() }
                        .disabled(status.coreRestartState.isInProgress)
                        LinkRow(label: status.coreInstallState.label, chevron: false) { status.installCore() }
                            .disabled(status.coreInstallState.isInProgress)
                    }
                }
            }
            .scrollBounceBehavior(.basedOnSize)
            if let note = status.note { Text(note).font(.system(size: 12.5)) }
            HStack {
                Text(status.versionString).font(.system(size: 12.5)).foregroundStyle(Color.panelMuted)
                Spacer()
                Button {
                    NSApplication.shared.terminate(nil)
                } label: {
                    Text("Quit").font(.system(size: 13.5)).padding(.horizontal, 16).frame(height: 34)
                }
                .buttonStyle(GlassButtonStyle(shape: Capsule()))
                .keyboardShortcut("q")
            }
        }
    }
}

struct FileTypesPage: View {
    @EnvironmentObject var status: FramelogStatus
    var back: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            PageHeader(title: "File types", back: back)
            Text("Types you switch off are skipped and don’t block “safe to format”.")
                .font(.system(size: 13))
                .foregroundStyle(Color.panelMuted)
                .fixedSize(horizontal: false, vertical: true)
            ScrollView {
                RowBox {
                    ForEach(status.fileTypes, id: \.ext) { type in
                        Toggle(
                            isOn: Binding(
                                get: { type.enabled }, set: { _ in status.toggleFileType(type.ext) })
                        ) {
                            HStack(spacing: 5) {
                                Text(type.custom ? "Added by you" : type.label)
                                Text(type.ext).foregroundStyle(Color.panelMuted)
                            }
                        }
                        .toggleStyle(PanelSwitchStyle())
                    }
                }
            }
            .scrollBounceBehavior(.basedOnSize)
            if let note = status.note { Text(note).font(.system(size: 12.5)) }
            HStack(spacing: 8) {
                WideButton(label: "Add type") { status.addFileType() }
                WideButton(label: "Reset") { status.resetFileTypes() }
            }
        }
    }
}

// macOS's own switch (Liquid Glass while it moves) at the end of a list row.
private struct PanelSwitchStyle: ToggleStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack {
            configuration.label
            Spacer(minLength: 8)
            Toggle(isOn: configuration.$isOn) { configuration.label }
                .toggleStyle(.switch)
                .labelsHidden()
                .tint(.panelBlue)
        }
        .font(.system(size: 14))
        .frame(minHeight: 40)
    }
}
