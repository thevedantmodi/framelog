import CoreGraphics
let d = CGMainDisplayID()
let o = [kCGDisplayShowDuplicateLowResolutionModes: true] as CFDictionary
let modes = (CGDisplayCopyAllDisplayModes(d, o) as? [CGDisplayMode]) ?? []
for m in modes { print(m.width, m.height, m.pixelWidth, m.pixelHeight) }
let hi = modes.filter { $0.pixelWidth == 2 * $0.width && $0.width >= 900 && $0.height >= 700 }
if let m = hi.min(by: { $0.width < $1.width }) {
    var c: CGDisplayConfigRef?
    CGBeginDisplayConfiguration(&c)
    CGConfigureDisplayWithDisplayMode(c, d, m, nil)
    print("set", m.width, m.height, CGCompleteDisplayConfiguration(c, .forSession).rawValue)
} else { print("no hidpi mode") }
