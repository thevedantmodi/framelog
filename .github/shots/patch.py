# Only on the build machine: open the real panel at once, over a plain backdrop.
import re
d='menubar/menubar/menubar/'
p=d+'PanelController.swift'; s=open(p).read()
s=s.replace('controller = PanelController(status: FramelogStatus())','controller = PanelController(status: FramelogStatus())\n        controller?.demoShow()',1)
s=s.replace('ContentView().environmentObject(status)','ContentView(page: demoPage()).environmentObject(status)',1)
s=s.replace('    func hide() {','''    func demoShow() {
        if UserDefaults.standard.string(forKey: "ShotStyle") == "Dark" { NSApp.appearance = NSAppearance(named: .darkAqua) }
        let screen = NSScreen.screens[0].frame
        let back = NSWindow(contentRect: screen, styleMask: [.borderless], backing: .buffered, defer: false)
        let dark = NSApp.effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua
        back.backgroundColor = dark ? NSColor(srgbRed: 0.11, green: 0.13, blue: 0.17, alpha: 1) : NSColor(srgbRed: 0.87, green: 0.90, blue: 0.94, alpha: 1)
        back.level = NSWindow.Level(rawValue: 24)
        back.isReleasedWhenClosed = false
        back.orderFrontRegardless()
        panel.level = .statusBar
        panel.setFrameOrigin(NSPoint(x: screen.midX - panelSize.width / 2, y: screen.midY - panelSize.height / 2))
        panel.makeKeyAndOrderFront(nil)
        NSApp.activate()
        status.panelOpened(true)
        demoBack = back
        let f = panel.frame
        try? "\\(Int(f.minX)) \\(Int(screen.height - f.maxY)) \\(Int(f.width)) \\(Int(f.height)) \\(NSScreen.screens[0].backingScaleFactor)".write(toFile: "/tmp/frame.txt", atomically: true, encoding: .utf8)
    }

    func hide() {''',1)
s=s.replace('    private var badge: AnyCancellable?','    private var badge: AnyCancellable?\n    private var demoBack: NSWindow?',1)
open(p,'w').write(s)
p=d+'DemoStatus.swift'; s=open(p).read()
s=s.replace('\n#endif','''
@MainActor func demoPage() -> PanelPage {
    switch UserDefaults.standard.string(forKey: "FramelogDemoPage") {
    case "receipt": return CardInfo(json: demoHistory()[0]).map { .receipt($0, back: .home) } ?? .home
    case "settings": return .settings
    case "library": return .libraryCheck(back: .home)
    default: return .home
    }
}
#endif''',1)
open(p,'w').write(s)

s=open(p).read().replace('/Volumes/Nate','/Volumes/Photo Backup').replace('"9.0.0"','"1.2.0"'); open(p,'w').write(s)
