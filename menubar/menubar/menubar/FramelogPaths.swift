import Foundation
import Darwin

nonisolated enum FramelogPaths {
    static var photosDir: URL {
        FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Photos")
    }
    static var catalogDB: URL    { photosDir.appendingPathComponent("catalog.db") }
    static var originalsDir: URL { photosDir.appendingPathComponent("originals") }
    // Uploads are taken from here only (config.WebExportDir in the Go core).
    static var webExportsDir: URL { photosDir.appendingPathComponent("processed/web") }
    static var framelogLog: URL  { photosDir.appendingPathComponent("framelog.log") }
    // Must match config.ReportsDir in the Go core — one receipt per verified card.
    static var reportsDir: URL     { photosDir.appendingPathComponent("reports") }

    // Must match launchd.GeneratePlist's CrashLogPath in the Go core — the
    // plist's StandardOutPath/StandardErrorPath, which only receives uncaught
    // panics or pre-logger startup failures (empty in normal operation).
    static var crashLog: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Logs/Framelog/crash.log")
    }

    // Must match config.SocketPath in the Go core.
    static var socket: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/Framelog/framelog.sock")
    }

    // framelogdBinary: checked in priority order.
    // 1. Bundled in Contents/MacOS/ next to the Swift executable (distribution path).
    // 2. Common manual locations for the dev workflow.
    static var framelogdBinary: URL? {
        let candidates: [URL] = [
            Bundle.main.executableURL?
                .deletingLastPathComponent()
                .appendingPathComponent("framelogd"),
            URL(fileURLWithPath: "/usr/local/bin/framelogd"),
            FileManager.default.homeDirectoryForCurrentUser
                .appendingPathComponent(".local/bin/framelogd"),
        ].compactMap { $0 }
        return candidates.first { FileManager.default.isExecutableFile(atPath: $0.path) }
    }
}
