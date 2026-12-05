import AppKit
import CoreImage.CIFilterBuiltins
import ServiceManagement
import SwiftUI

struct MenuPanel: View {
    @ObservedObject var model: MenuModel
    let showAbout: () -> Void
    @State private var search = ""
    private var text: (String) -> String { model.language.text }
    private var state: IndicatorState { model.state }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            switch model.page {
            case .home: mainPanel
            case .settings: settingsPanel.font(.subheadline)
            case .groups: groupsPanel.font(.subheadline)
            }
        }
        .padding(14)
        .frame(width: 336, alignment: .leading)
        .fixedSize(horizontal: false, vertical: true)
        .environment(\.locale, Locale(identifier: model.language.rawValue))
    }

    @ViewBuilder private var mainPanel: some View {
        HStack {
            Text(verbatim: BOESWhatsAppPagerApp.name).font(.headline)
            Spacer()
            Button(action: showAbout) { Image(systemName: "info.circle") }
                .buttonStyle(.borderless)
                .help(text("about.title"))
                .accessibilityLabel(text("about.title"))
            Button { model.page = .settings } label: { Image(systemName: "gearshape") }
                .buttonStyle(.borderless)
                .keyboardShortcut(",", modifiers: .command)
                .help(text("settings"))
                .accessibilityLabel(text("settings"))
        }
        Divider()
        if state.pending > 0 || ["online", "syncing", "offline"].contains(state.status) {
            HStack(spacing: 8) {
                Label {
                    Text(verbatim: state.pending == 0 ? text("indicator.off") : String(format: text("pending.count"), state.pending))
                } icon: {
                    Image(state.pending > 0 ? "MenuMarkUnread" : "MenuMark")
                        .renderingMode(state.pending > 0 ? .original : .template)
                        .resizable().scaledToFit().frame(width: 21, height: 16)
                }
                .font(.subheadline.weight(.semibold))
                if state.pending > 0 {
                    Spacer(minLength: 8)
                    Button(text("clearAlerts"), action: model.clearAlerts)
                        .buttonStyle(.bordered)
                        .controlSize(.small)
                        .disabled(!state.canEdit)
                }
            }
        }
        HStack {
            if ["connecting", "syncing"].contains(state.status) { ProgressView().controlSize(.small) }
            Text(verbatim: text("status." + state.status))
                .font(.subheadline)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
        }
        if let code = state.qr, state.status == "pairing" {
            QRCode(code: code, label: text("qr.label")).frame(maxWidth: .infinity)
            Text(verbatim: text("qr.instructions"))
                .font(.callout)
                .fixedSize(horizontal: false, vertical: true)
        }
        if ["expired", "pairError", "loggedOut", "offline", "connectionError", "helperError", "storageError"].contains(state.status) {
            Button(text(state.status == "expired" || state.status == "loggedOut" ? "newQR" : "retry")) { model.retry() }
        }
        Divider()
        HStack {
            Spacer()
            Button(text("quit")) { NSApp.terminate(nil) }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .help(text("app.quit"))
        }
    }

    private func backButton(to page: MenuPage) -> some View {
        Button { model.page = page } label: {
            Image(systemName: "chevron.backward").frame(width: 20, height: 20)
        }
        .buttonStyle(.borderless)
        .help(text("back"))
        .accessibilityLabel(text("back"))
    }

    @ViewBuilder private var settingsPanel: some View {
        HStack(spacing: 8) {
            backButton(to: .home)
            Text(verbatim: text("settings")).font(.headline)
        }
        Divider()
        VStack(alignment: .leading, spacing: 7) {
            Label(text("language"), systemImage: "globe").fontWeight(.semibold)
            Picker(text("language"), selection: $model.language) {
                ForEach(AppLanguage.allCases) { lang in Text(verbatim: lang.name).tag(lang) }
            }
            .labelsHidden()
            .pickerStyle(.segmented)
        }
        Divider()
        VStack(alignment: .leading, spacing: 8) {
            Toggle(text("settings.login"), isOn: Binding(
                get: { model.loginStatus == .enabled || model.loginStatus == .requiresApproval },
                set: model.setLogin))
            Toggle(text("settings.dock"), isOn: Binding(get: { model.dockVisible }, set: model.setDockVisible))
            Toggle(text("settings.alertSound"), isOn: $model.alertSoundEnabled)
            if model.loginStatus == .requiresApproval {
                Button(text("settings.loginItems")) { SMAppService.openSystemSettingsLoginItems() }.controlSize(.small)
            }
            if let error = model.settingsError { Text(verbatim: text(error)).font(.caption).foregroundStyle(.secondary) }
        }
        .toggleStyle(.checkbox)
        Divider()
        VStack(alignment: .leading, spacing: 8) {
            Label(text("filters"), systemImage: "bell").fontWeight(.semibold)
            ForEach(["direct", "mentions", "replies"], id: \.self) { key in
                Toggle(text("filter." + key), isOn: Binding(
                    get: { state.filters[key] ?? false },
                    set: { model.setFilter(key, enabled: $0) }
                )).disabled(!state.canEdit)
            }
            Button {
                search = ""
                model.page = .groups
                if state.groupsState != "ready" { model.refreshGroups() }
            } label: {
                HStack {
                    Text(verbatim: text("groups"))
                    Spacer()
                    Text(verbatim: "\(state.groups.filter(\.selected).count)").foregroundStyle(.secondary)
                    Image(systemName: "chevron.right").font(.caption)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(text("groups"))
        }
        .toggleStyle(.checkbox)
    }

    @ViewBuilder private var groupsPanel: some View {
        HStack(spacing: 8) {
            backButton(to: .settings)
            Text(verbatim: text("groups")).font(.headline)
            Spacer()
            Button(text("refresh")) { model.refreshGroups() }
                .controlSize(.small)
                .disabled(state.groupsState == "loading" || !["online", "syncing"].contains(state.status))
        }
        Divider()
        Text(verbatim: text("groups.hint")).font(.callout).foregroundStyle(.secondary)
        if state.groupsState == "loading" { ProgressView().controlSize(.small) }
        if state.groupsState == "error" {
            Text(verbatim: text("groups.error")).foregroundStyle(.secondary)
        }
        if state.groups.isEmpty {
            if state.groupsState != "loading" && state.groupsState != "error" {
                Text(verbatim: text(state.groupsState == "ready" ? "groups.empty" : "groups.connect"))
                    .foregroundStyle(.secondary)
            }
        } else {
            TextField(text("search"), text: $search)
            let matches = state.groups.filter { search.isEmpty || $0.name.localizedCaseInsensitiveContains(search) }
            if matches.isEmpty { Text(verbatim: text("groups.noMatch")).foregroundStyle(.secondary) }
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 9) {
                    ForEach(matches) { group in
                        Toggle(isOn: Binding(get: { group.selected }, set: { model.setFilter("group:" + group.id, enabled: $0) })) {
                            Text(verbatim: group.name.isEmpty ? group.id : group.name).lineLimit(2)
                        }
                        .toggleStyle(.checkbox)
                        .disabled(!state.canEdit)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(2)
            }
            .frame(height: min(250, CGFloat(max(1, matches.count)) * 34))
        }
    }
}

private struct QRCode: View {
    let code: String
    let label: String
    private static let context = CIContext()

    private var codeImage: CGImage? {
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(code.utf8)
        filter.correctionLevel = "M"
        guard let output = filter.outputImage else { return nil }
        return Self.context.createCGImage(output, from: output.extent)
    }

    var body: some View {
        if let image = codeImage {
            let modules = image.width
            let scale = max(1, 246 / (modules + 8))
            Image(decorative: image, scale: 1)
                .interpolation(.none)
                .resizable()
                .frame(width: CGFloat(modules * scale), height: CGFloat(modules * scale))
                .padding(CGFloat(scale * 4))
                .background(.white)
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(label)
        }
    }
}
