import SwiftUI

struct ContentView: View {
    @EnvironmentObject var status: FramelogStatus

    var body: some View {
        // FL-403: status line — see statusDisplayString for the state table.
        Text(status.displayString)
            .foregroundStyle(.secondary)

        // Only populated during "Core restarting…" when crash.log has
        // content — see crashReason(). Most restarts (launchd RunAtLoad,
        // machine reboot) leave this nil, which is normal, not a bug.
        if let reason = status.lastCrashReason {
            Text("Reason: \(reason)")
                .font(.footnote)
                .foregroundStyle(.secondary)
        }

        // Short "Done" banner for a minute after a run finishes.
        if let finished = status.finishedLine {
            Text(finished)
        }

        // Live progress while copying / importing / backing up / verifying:
        // step + count, bar, current file, elapsed / ETA, pipeline checklist.
        if let line = status.activityLine {
            Text(line)
            if let bar = status.progressLine {
                Text(bar)
                    .monospacedDigit()
            }
            if let file = status.activityFile {
                Text(file)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            if let timing = status.runTimingLine {
                Text(timing)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            if let steps = status.runStepsLine {
                Text(steps)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
        }

        Divider()

        // While a card is in: what's new on it, seconds after insertion.
        if let preview = status.cardPreview {
            Text(previewLine(preview))
            ForEach(previewDetailLines(preview), id: \.self) { line in
                Text(line)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
        }

        // Last card verification: the "can I format it?" answer up front,
        // details (what was copied, where it's verified, what's wrong) in
        // a submenu so the main menu stays short.
        if let card = status.lastCard {
            Menu(cardVerdictLine(card)) {
                ForEach(cardDetailLines(card), id: \.self) { line in
                    Text(line)
                }
                Divider()
                if card.reportPath != nil {
                    Button("Open Card Report") { status.openLastCardReport() }
                }
                Button("Open Reports Folder") { status.openReportsFolder() }
            }
            if let proof = cardProofLine(card) {
                Text(proof)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            if card.reportPath != nil {
                Button("Open Receipt") { status.openLastCardReport() }
            }
            // Every recent card's verdict, each opening its own receipt.
            if status.cardHistory.count > 1 {
                Menu("Recent Cards") {
                    ForEach(status.cardHistory, id: \.id) { past in
                        if let path = past.reportPath {
                            Button(cardHistoryLine(past)) { status.openReport(path) }
                        } else {
                            Text(cardHistoryLine(past))
                        }
                    }
                    Divider()
                    Button("Open Reports Folder") { status.openReportsFolder() }
                }
            }
        } else {
            Text("No card checked yet")
                .foregroundStyle(.secondary)
        }
        switch status.verifyState {
        case .idle:
            Button("Verify Card Now") { status.verifyCard() }
        case .running:
            Button("Verifying card…") {}
                .disabled(true)
        case .finished(let message):
            Text(message)
                .foregroundStyle(.secondary)
            Button("Verify Card Again") { status.verifyCard() }
        }

        Divider()

        // Backup state + degraded-capability warnings from the daemon's
        // status response — surfaced here so a missing rclone or unplugged
        // backup drive is visible without tailing framelog.log.
        if let backupLine = status.backupLine {
            Text(backupLine)
                .foregroundStyle(.secondary)
        }
        if let problem = status.backupProblem {
            Text(problem)
        }
        switch status.backupRetryState {
        case .idle:
            if status.backupPending {
                Button("Retry Backup") { status.retryBackup() }
            }
        case .running:
            Button("Backing up…") {}
                .disabled(true)
        case .finished(let message):
            Text(message)
                .foregroundStyle(.secondary)
        }
        ForEach(status.capabilityNotes, id: \.self) { note in
            Text("⚠ \(note)")
                .foregroundStyle(.secondary)
        }

        // Which camera file types are imported. A type switched off here is
        // skipped and doesn't block "safe to format"; an unknown type does.
        if !status.fileTypes.isEmpty {
            Menu("File Types") {
                ForEach(status.fileTypes, id: \.ext) { type in
                    Toggle(
                        isOn: Binding(
                            get: { type.enabled },
                            set: { _ in status.toggleFileType(type.ext) }
                        )
                    ) {
                        Text(fileTypeMenuLabel(type))
                    }
                }
                Divider()
                Button("Add File Type…") { status.addFileType() }
                Button("Reset to Defaults") { status.resetFileTypes() }
                if let message = status.fileTypesMessage {
                    Text(message)
                }
            }
        }

        Divider()

        // FL-402: Login item toggle. .requiresApproval shows "(check System Settings)" suffix.
        Toggle(
            isOn: Binding(
                get: { status.loginItemIsOn },
                set: { _ in status.toggleLoginItem() }
            )
        ) {
            Text(status.loginItemLabel)
        }
        .disabled(!status.loginItemIsEnabled)

        Divider()

        // Pause/resume: a single global toggle covering ingest + outgest,
        // automatic (SD card / export watcher) and manual alike.
        Button(status.isPaused ? "Resume Framelog" : "Pause Framelog") {
            status.togglePause()
        }
        .disabled(status.pauseToggleInFlight)

        if status.isPaused {
            Text("Paused — ingest and outgest are stopped")
                .foregroundStyle(.secondary)
        }

        Divider()

        // FL-404: Manual runs. The core's reply is shown under each button.
        Button(status.ingestState.isRunning ? "Running Ingest…" : "Run Ingest Now") {
            status.runIngest()
        }
        .disabled(status.ingestState.isRunning || status.isPaused)
        if case .finished(let message) = status.ingestState {
            Text(message)
                .foregroundStyle(.secondary)
        }

        Button(status.outgestState.isRunning ? "Running Outgest…" : "Run Outgest Now") {
            status.runOutgest()
        }
        .disabled(status.outgestState.isRunning || status.isPaused)
        if case .finished(let message) = status.outgestState {
            Text(message)
                .foregroundStyle(.secondary)
        }

        Divider()

        // FL-603: Install the Go daemon as a launchd agent.
        Button(status.coreInstallState.label) { status.installCore() }
            .disabled(status.coreInstallState.isInProgress)
        // launchctl kickstart -k — cheaper than reinstalling when the daemon
        // just needs a kick (hung, or picking up an on-disk config change).
        Button(status.coreRestartState.label) { status.restartCore() }
            .disabled(status.coreRestartState.isInProgress)
        Button("Set Git Remote…") { status.configureGitRemote() }

        Divider()

        // FL-406
        Button("Open Log File") { status.openLogFile() }
        Button("Set Backup Drive…") { status.chooseAndSetBackupDrive() }
        Button("Run Setup") { status.runSetup() }

        Divider()

        // Display the app version string
        Text(status.versionString)
            .font(.footnote)
            .foregroundStyle(.tertiary)

        Button("Quit Framelog") {
            NSApplication.shared.terminate(nil)
        }
    }
}
