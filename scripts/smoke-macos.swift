import CoreGraphics
import Foundation

// Run the app from the extracted release ZIP, using a fresh local configuration.
func opensMainWindow(_ bundlePath: String) throws -> Bool {
    guard let executable = Bundle(path: bundlePath)?.executableURL else { return false }
    let config = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: config, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: config) }

    let app = Process()
    app.executableURL = executable
    var environment = ProcessInfo.processInfo.environment
    environment["COLAB_TOOLS_CONFIG_DIR"] = config.path
    app.environment = environment
    try app.run()
    defer {
        if app.isRunning { app.terminate() }
        app.waitUntilExit()
    }

    let deadline = Date().addingTimeInterval(45)
    while app.isRunning && Date() < deadline {
        let windows = CGWindowListCopyWindowInfo(.optionOnScreenOnly, kCGNullWindowID) as? [[String: Any]] ?? []
        for window in windows {
            guard window[kCGWindowOwnerPID as String] as? Int32 == app.processIdentifier,
                  window[kCGWindowLayer as String] as? Int == 0,
                  let bounds = window[kCGWindowBounds as String] as? [String: CGFloat],
                  let width = bounds["Width"], let height = bounds["Height"],
                  width >= 800, height >= 500 else { continue }
            print("Opened main window (\(Int(width)) × \(Int(height))) from \(bundlePath)")
            return true
        }
        Thread.sleep(forTimeInterval: 0.25)
    }
    return false
}

guard CommandLine.arguments.count == 2, try opensMainWindow(CommandLine.arguments[1]) else {
    fputs("Failed to open the packaged app's main window\n", stderr)
    exit(1)
}
