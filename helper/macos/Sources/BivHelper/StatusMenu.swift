import AppKit
import HelperCore

@MainActor
final class StatusMenu: NSObject {
    private let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    private let state = NSMenuItem()
    private let stop: NSMenuItem
    private let language: Language
    var onStop: (() -> Void)?

    init(language: Language) {
        self.language = language
        stop = NSMenuItem(title: Word.stop.text(language), action: #selector(stopControl), keyEquivalent: "")
        super.init()
        let menu = NSMenu()
        menu.autoenablesItems = false
        state.isEnabled = false
        stop.target = self
        menu.addItem(state)
        menu.addItem(stop)
        item.menu = menu
        setActive(false)
    }

    func setActive(_ active: Bool) {
        state.title = (active ? Word.using : Word.idle).text(language)
        let image = Self.image(active ? TrayArt.active : TrayArt.idle)
        image?.isTemplate = true
        image?.accessibilityDescription = state.title
        item.button?.image = image
        item.button?.title = image == nil ? "Biv" : ""
        item.button?.toolTip = state.title
        stop.isEnabled = active
    }

    private static func image(_ name: String) -> NSImage? {
        guard let pngs = TrayArt.representations(name) else { return nil }
        let image = NSImage(size: NSSize(width: 18, height: 18))
        for png in pngs {
            guard let rep = NSBitmapImageRep(data: png) else { return nil }
            rep.size = NSSize(width: 18, height: 18)
            image.addRepresentation(rep)
        }
        return image
    }

    @objc private func stopControl() { onStop?() }
}
