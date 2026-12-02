import AppKit
import SwiftUI

struct AboutPanel: View {
    @ObservedObject var model: MenuModel
    private static let repository = URL(string: "https://github.com/boesbo/BOES-WhatsApp-Pager")!

    var body: some View {
        let text = model.language.text
        VStack(spacing: 8) {
            if let icon = NSRunningApplication.current.icon {
                Image(nsImage: icon).resizable().frame(width: 64, height: 64).accessibilityHidden(true)
            }
            Text(verbatim: BOESWhatsAppPagerApp.name).font(.headline)
            if let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String,
               let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String {
                let release = Self.repository.appendingPathComponent("releases/tag/v\(version)")
                Link(destination: release) {
                    Text(verbatim: String(format: text("about.version"), "\(version) (\(build))"))
                        .font(.caption).foregroundStyle(.secondary)
                }
                .buttonStyle(.plain)
                .help(text("about.releaseNotes"))
                .accessibilityHint(text("about.releaseNotes"))
            }
            Text(verbatim: text("about.author")).fontWeight(.semibold)
            Text(verbatim: text("about.description"))
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
            Link(text("about.github"), destination: Self.repository)
        }
        .font(.callout)
        .frame(width: 280)
        .padding(20)
        .environment(\.locale, Locale(identifier: model.language.rawValue))
    }
}
