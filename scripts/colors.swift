// Covers this Mac's main display with a picture of known sRGB colors for
// the given seconds, then quits: the reference of the color proofs with a
// real RDP client (cmd/mardp/freerdp_color_test.go, SPEC §15.3). It posts
// no input to the desktop.
//
// usage: colors patches <seconds>
//        colors detail <seconds> <reference.png>
//
// patches: twelve patches, four across and three down, the colorPatches
// of freerdp_color_test.go. detail: colored text on white and on black, one
// pixel wide colored lines, a hue gradient and colored noise, written to
// <reference.png> as drawn, one pixel a point (the display's scale must be 1).
import AppKit

let args = CommandLine.arguments
let mode = args.count > 1 ? args[1] : "patches"
let seconds = args.count > 2 ? Double(args[2]) ?? 30 : 30

let patches: [(Int, Int, Int)] = [
    (255, 0, 0), (0, 255, 0), (0, 0, 255), (255, 255, 0),
    (0, 255, 255), (255, 0, 255), (255, 128, 0), (128, 0, 255),
    (255, 255, 255), (128, 128, 128), (0, 0, 0), (230, 180, 150),
]

func srgb(_ r: Int, _ g: Int, _ b: Int) -> NSColor {
    NSColor(srgbRed: CGFloat(r) / 255, green: CGFloat(g) / 255, blue: CGFloat(b) / 255, alpha: 1)
}

// PatchView draws the patches.
final class PatchView: NSView {
    override func draw(_ dirty: NSRect) {
        let w = bounds.width / 4, h = bounds.height / 3
        for (i, p) in patches.enumerated() {
            let col = CGFloat(i % 4), row = CGFloat(i / 4)
            srgb(p.0, p.1, p.2).setFill()
            // AppKit's y grows upwards: row 0 is the top one.
            NSRect(x: col * w, y: bounds.height - (row + 1) * h, width: w, height: h).fill()
        }
    }
}

// DetailView draws the detail picture, the same each time (a fixed seed).
// Its top half is four bands of text, its bottom half lines, the gradient
// and the noise; detailRegions in freerdp_color_test.go names them.
final class DetailView: NSView {
    override var isFlipped: Bool { true }
    override func draw(_ dirty: NSRect) {
        let W = bounds.width, H = bounds.height
        let colors = patches.filter { !($0 == (255, 255, 255) || $0 == (0, 0, 0) || $0 == (128, 128, 128)) }
        let text = "The quick brown fox jumps over the lazy dog 0123456789 — mardp color proof "
        // Text: on white (0..H/4) and on black (H/4..H/2).
        for band in 0..<2 {
            let top = CGFloat(band) * H / 4
            (band == 0 ? NSColor.white : NSColor.black).setFill()
            NSRect(x: 0, y: top, width: W, height: H / 4).fill()
            var y = top + 4
            var i = 0
            while y + 18 < top + H / 4 {
                let p = colors[i % colors.count]
                let attrs: [NSAttributedString.Key: Any] = [
                    .font: NSFont.systemFont(ofSize: 14), .foregroundColor: srgb(p.0, p.1, p.2),
                ]
                (String(repeating: text, count: 3) as NSString).draw(at: NSPoint(x: 4, y: y), withAttributes: attrs)
                y += 18
                i += 1
            }
        }
        // Lines (H/2..5H/8): one pixel wide vertical lines of each color on
        // white, two pixels apart.
        NSColor.white.setFill()
        NSRect(x: 0, y: H / 2, width: W, height: H / 8).fill()
        var x: CGFloat = 0
        var i = 0
        while x < W {
            let p = colors[i % colors.count]
            srgb(p.0, p.1, p.2).setFill()
            NSRect(x: x, y: H / 2, width: 1, height: H / 8).fill()
            x += 3
            i += 1
        }
        // The hue gradient (5H/8..6H/8).
        let steps = Int(W)
        for s in 0..<steps {
            NSColor(calibratedHue: CGFloat(s) / CGFloat(steps), saturation: 1, brightness: 1, alpha: 1)
                .usingColorSpace(.sRGB)!.setFill()
            NSRect(x: CGFloat(s), y: 5 * H / 8, width: 1, height: H / 8).fill()
        }
        // Colored noise (6H/8..H), cells of 2 by 2 pixels.
        var seed: UInt64 = 42
        func next() -> Int {
            seed = seed &* 6364136223846793005 &+ 1442695040888963407
            return Int((seed >> 33) & 0xff)
        }
        var y: CGFloat = 6 * H / 8
        while y < H {
            var x: CGFloat = 0
            while x < W {
                srgb(next(), next(), next()).setFill()
                NSRect(x: x, y: y, width: 2, height: 2).fill()
                x += 2
            }
            y += 2
        }
    }
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let screen = NSScreen.main ?? NSScreen.screens[0]
let frame = screen.frame
let window = NSWindow(contentRect: frame, styleMask: [.borderless], backing: .buffered, defer: false)
window.level = .screenSaver
window.colorSpace = .sRGB
let view: NSView = mode == "detail" ? DetailView(frame: NSRect(origin: .zero, size: frame.size))
    : PatchView(frame: NSRect(origin: .zero, size: frame.size))
window.contentView = view
window.orderFrontRegardless()
if mode == "detail", args.count > 3 {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(frame.width), pixelsHigh: Int(frame.height),
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
        bytesPerRow: 0, bitsPerPixel: 0)!.retagging(with: .sRGB)!
    view.cacheDisplay(in: view.bounds, to: rep)
    try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: args[3]))
}
print("screen \(Int(frame.width))x\(Int(frame.height)) scale \(screen.backingScaleFactor)")
fflush(stdout)
DispatchQueue.main.asyncAfter(deadline: .now() + seconds) { app.terminate(nil) }
app.run()
