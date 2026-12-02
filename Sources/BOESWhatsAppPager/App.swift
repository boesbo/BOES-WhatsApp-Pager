import AppKit
import Combine
import SwiftUI

@main
enum BOESWhatsAppPagerApp {
    static let name = "BOES WhatsApp Pager"

    @MainActor static func main() {
        let app = NSApplication.shared
        let delegate = AppDelegate()
        app.delegate = delegate
        withExtendedLifetime(delegate) { app.run() }
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private let model = MenuModel()
    private let menu = NSMenu()
    private var item: NSStatusItem?
    private var menuIsOpen = false
    private var aboutWindow: NSWindow?
    private var subscriptions = Set<AnyCancellable>()

    func applicationDidFinishLaunching(_ notification: Notification) {
        model.setDockVisible(model.dockVisible)
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        self.item = item
        item.autosaveName = "WhatsAppMenuIndicator"
        item.button?.imagePosition = .imageOnly

        let controls = NSMenuItem()
        let panel = MenuPanel(model: model, showAbout: { [weak self] in self?.showAbout() })
            .onGeometryChange(for: CGSize.self) { $0.size } action: { [weak controls] size in
                controls?.view?.setFrameSize(size)
            }
        let content = NSHostingView(rootView: panel)
        content.setFrameSize(content.fittingSize)
        controls.view = content
        menu.autoenablesItems = false
        menu.showsStateColumn = false
        menu.addItem(controls)
        menu.delegate = self
        item.menu = menu

        let idleIcon = menuIcon(named: "MenuMark", fallback: "bubble.left")
        let unreadIcon = menuIcon(named: "MenuMarkUnread", fallback: "bubble.left.fill")
        model.$state.map { $0.pending > 0 }.removeDuplicates().combineLatest(model.$language).sink { [weak self] unread, language in
            guard let button = self?.item?.button else { return }
            button.image = unread ? unreadIcon : idleIcon
            let detail = language.text(unread ? "indicator.on" : "indicator.off")
            let label = BOESWhatsAppPagerApp.name + ", " + detail
            button.setAccessibilityLabel(label)
            button.toolTip = label
        }.store(in: &subscriptions)
        model.$language.removeDuplicates().sink { [weak self] in self?.updateAppMenu($0) }
            .store(in: &subscriptions)

        model.start()
        NSWorkspace.shared.notificationCenter.addObserver(self, selector: #selector(didWake(_:)),
            name: NSWorkspace.didWakeNotification, object: nil)
        if !UserDefaults.standard.bool(forKey: "introduced") {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in
                UserDefaults.standard.set(true, forKey: "introduced")
                self?.showMenu()
            }
        }
    }

    private func menuIcon(named name: String, fallback: String) -> NSImage? {
        let image = NSImage(named: name) ?? NSImage(systemSymbolName: fallback, accessibilityDescription: nil)
        image?.isTemplate = true
        image?.size = NSSize(width: 18, height: 18)
        return image
    }

    private func updateAppMenu(_ language: AppLanguage) {
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: language.text("about.title"), action: #selector(showAbout), keyEquivalent: "").target = self
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: language.text("settings") + "…", action: #selector(showSettings), keyEquivalent: ",").target = self
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: language.text("app.quit"), action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        let root = NSMenu()
        let appItem = NSMenuItem()
        appItem.submenu = appMenu
        root.addItem(appItem)
        NSApp.mainMenu = root
        aboutWindow?.title = language.text("about.windowTitle")
    }

    func menuWillOpen(_ menu: NSMenu) {
        menuIsOpen = true
        model.refreshLogin()
        if model.state.status == "expired" { model.retry() }
    }

    func menuDidClose(_ menu: NSMenu) {
        menuIsOpen = false
        model.page = .home
    }

    private func showMenu() {
        if !menuIsOpen { item?.button?.performClick(nil) }
    }

    @objc private func showSettings() {
        model.page = .settings
        showMenu()
    }

    @objc private func showAbout() {
        if menuIsOpen { menu.cancelTracking() }
        if #available(macOS 14, *) { NSApp.activate() }
        else { NSApp.activate(ignoringOtherApps: true) }
        if aboutWindow == nil {
            let window = NSWindow(contentViewController: NSHostingController(rootView: AboutPanel(model: model)))
            window.styleMask = [.titled, .closable]
            window.isReleasedWhenClosed = false
            window.center()
            aboutWindow = window
        }
        aboutWindow?.title = model.language.text("about.windowTitle")
        aboutWindow?.makeKeyAndOrderFront(nil)
    }

    @objc private func didWake(_ notification: Notification) { model.didWake() }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        showMenu()
        return false
    }

    func applicationWillTerminate(_ notification: Notification) {
        NSWorkspace.shared.notificationCenter.removeObserver(self)
        model.stop()
    }
}
