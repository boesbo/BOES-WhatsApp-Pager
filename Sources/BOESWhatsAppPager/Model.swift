import AppKit
import Combine
import Foundation
import ServiceManagement

enum MenuPage {
    case home, settings, groups
}

struct ChatGroup: Decodable, Identifiable {
    let id: String
    let name: String
    let selected: Bool
}

struct IndicatorState: Decodable {
    var status = "connecting"
    var qr: String?
    var groupsState = "idle"
    var filters: [String: Bool] = [:]
    var groups: [ChatGroup] = []
    var pending = 0

    var canEdit: Bool {
        !filters.isEmpty && status != "storageError" && status != "helperError"
    }
}

enum AppLanguage: String, CaseIterable, Identifiable {
    case en, es, it
    var id: String { rawValue }

    var name: String {
        switch self { case .it: return "Italiano"; case .es: return "Español"; case .en: return "English" }
    }

    static var initial: Self {
        if let saved = UserDefaults.standard.string(forKey: "language"), let value = Self(rawValue: saved) {
            return value
        }
        for language in Locale.preferredLanguages {
            if let value = Self(rawValue: String(language.prefix(2))) { return value }
        }
        return .en
    }

    func text(_ key: String) -> String {
        let path = Bundle.main.path(forResource: rawValue, ofType: "lproj")
        let bundle = path.flatMap(Bundle.init(path:)) ?? .main
        return bundle.localizedString(forKey: key, value: nil, table: nil)
    }
}

@MainActor
final class MenuModel: ObservableObject {
    @Published private(set) var state = IndicatorState()
    @Published var page = MenuPage.home
    @Published private(set) var dockVisible = UserDefaults.standard.bool(forKey: "ShowsInDock")
    @Published private(set) var loginStatus = SMAppService.mainApp.status
    @Published private(set) var settingsError: String?
    @Published var language = AppLanguage.initial {
        didSet { UserDefaults.standard.set(language.rawValue, forKey: "language") }
    }
    @Published var alertSoundEnabled = UserDefaults.standard.bool(forKey: "AlertSoundEnabled") {
        didSet { UserDefaults.standard.set(alertSoundEnabled, forKey: "AlertSoundEnabled") }
    }

    private lazy var alertSound = NSSound(named: "Pop")
    private var hadUnreadMessages: Bool?
    private var process: Process?
    private var input: FileHandle?
    private var restarting = false
    private var quitting = false

    func start() {
        guard process == nil, !quitting else { return }
        let p = Process()
        guard let helper = Bundle.main.url(forAuxiliaryExecutable: "whatsapp-helper") else {
            state.status = "helperError"
            return
        }
        let data = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("it.boes.WhatsAppMenu", isDirectory: true)
        let commands = Pipe()
        let events = Pipe()
        p.executableURL = helper
        p.arguments = ["-data", data.path]
        p.standardInput = commands
        p.standardOutput = events
        p.standardError = FileHandle.nullDevice
        do {
            try p.run()
        } catch {
            state.status = "helperError"
            return
        }
        process = p
        input = commands.fileHandleForWriting
        hadUnreadMessages = nil
        state.status = "connecting"
        state.qr = nil
        let output = events.fileHandleForReading
        DispatchQueue.global(qos: .utility).async { [weak self] in
            var buffer = Data()
            while true {
                let part = output.availableData
                if part.isEmpty { break }
                buffer.append(part)
                while let newline = buffer.firstIndex(of: 10) {
                    let line = buffer[..<newline]
                    if let update = try? JSONDecoder().decode(IndicatorState.self, from: Data(line)) {
                        DispatchQueue.main.async { [weak self] in
                            guard let self, self.process === p, !self.restarting, !self.quitting else { return }
                            self.receive(update)
                        }
                    }
                    buffer.removeSubrange(...newline)
                }
            }
            try? output.close()
            p.waitUntilExit()
            DispatchQueue.main.async { [weak self] in self?.ended(p) }
        }
    }

    private func receive(_ update: IndicatorState) {
        let wasUnread = hadUnreadMessages
        hadUnreadMessages = update.status == "storageError" ? nil : update.pending > 0
        state = update

        // The first valid snapshot restores the unread indicator silently.
        guard alertSoundEnabled, wasUnread == false, hadUnreadMessages == true else { return }
        if let alertSound {
            if alertSound.isPlaying { alertSound.stop() }
            alertSound.play()
        } else {
            NSSound.beep()
        }
    }

    func retry() {
        guard !quitting, !restarting else { return }
        guard process != nil else { start(); return }
        restarting = true
        state.status = "connecting"
        state.qr = nil
        try? input?.close()
        input = nil
    }

    private func ended(_ p: Process) {
        guard process === p else { return }
        process = nil
        try? input?.close()
        input = nil
        if restarting && !quitting {
            restarting = false
            start()
        } else if !quitting && state.status != "storageError" {
            state.status = "helperError"
            state.qr = nil
        }
    }

    func setFilter(_ key: String, enabled: Bool) {
        send(["action": "filter", "key": key, "enabled": enabled])
    }

    func refreshGroups() { send(["action": "groups"]) }

    func clearAlerts() { send(["action": "clearAlerts"]) }

    func setDockVisible(_ visible: Bool) {
        let policy: NSApplication.ActivationPolicy = visible ? .regular : .accessory
        guard NSApp.activationPolicy() == policy || NSApp.setActivationPolicy(policy) else {
            settingsError = "settings.dockError"
            return
        }
        dockVisible = visible
        UserDefaults.standard.set(visible, forKey: "ShowsInDock")
        settingsError = nil
    }

    func refreshLogin() { loginStatus = SMAppService.mainApp.status }

    func setLogin(_ enabled: Bool) {
        do {
            if enabled { try SMAppService.mainApp.register() }
            else { try SMAppService.mainApp.unregister() }
            settingsError = nil
        } catch {
            settingsError = "settings.loginError"
        }
        refreshLogin()
    }

    func didWake() { send(["action": "wake"]) }

    private func send(_ command: [String: Any]) {
        guard let input, !restarting, !quitting else { return }
        do {
            var data = try JSONSerialization.data(withJSONObject: command)
            data.append(10)
            try input.write(contentsOf: data)
        } catch {
            state.status = "helperError"
            state.qr = nil
        }
    }

    func stop() {
        quitting = true
        try? input?.close()
        input = nil
    }
}
