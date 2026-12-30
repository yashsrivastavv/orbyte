import SafariServices
import SwiftUI

// MARK: - Roles and statuses

enum Role {
    static func color(_ role: String?) -> Color {
        switch role {
        case "core": return .accentColor
        case "dev": return .blue
        case "qa": return .orange
        case "review": return .purple
        default: return .gray
        }
    }

    static func label(_ role: String?) -> String {
        switch role {
        case "core": return "Core"
        case "dev": return "Dev"
        case "qa": return "QA"
        case "review": return "Review"
        default: return role?.capitalized ?? ""
        }
    }
}

/// A crew member's portrait (Crew01-30), the same one the desktop shows:
/// the default names have their own, any other name gets one by its hash
/// (FNV-1a, as in the desktop's app.js).
enum Portrait {
    static let byName: [String: Int] = ["forge": 1, "anvil": 4, "atlas": 3, "bolt": 23, "rivet": 14,
                                        "sentry": 7, "probe": 6, "warden": 18, "lens": 10, "prism": 17, "optic": 5]

    static func asset(for name: String) -> String {
        let key = name.lowercased()
        var n = byName[key] ?? 0
        if n == 0 {
            var x: UInt32 = 2_166_136_261
            for u in key.unicodeScalars { x ^= u.value; x = x &* 16_777_619 }
            n = Int(x % 30) + 1
        }
        return String(format: "Crew%02d", n)
    }
}

struct Avatar: View {
    var name: String
    var role: String?
    var size: CGFloat = 36
    /// false for a role rather than an agent (a plan's tasks): a letter.
    var portrait: Bool = true

    var body: some View {
        let c = Role.color(role)
        ZStack {
            if portrait, !name.isEmpty, ["dev", "qa", "review"].contains(role ?? "dev") {
                Image(Portrait.asset(for: name)).resizable().interpolation(.high).scaledToFill()
                    .frame(width: size, height: size)
                    .clipShape(RoundedRectangle(cornerRadius: size * 0.3, style: .continuous))
            } else if role == "core" {
                // Core is Orbyte's icon: the coloured mark on its dark tile, as on the desktop.
                RoundedRectangle(cornerRadius: size * 0.3, style: .continuous).fill(Color(red: 11.0 / 255.0, green: 14.0 / 255.0, blue: 20.0 / 255.0))
                RoundedRectangle(cornerRadius: size * 0.3, style: .continuous).strokeBorder(.white.opacity(0.14), lineWidth: 1)
                Image("CoreMark").resizable().interpolation(.high).scaledToFit().padding(size * 0.1)
            } else {
                RoundedRectangle(cornerRadius: size * 0.3, style: .continuous).fill(c.opacity(0.16))
                Text(String(name.prefix(1)).uppercased())
                    .font(.system(size: size * 0.44, weight: .semibold, design: .rounded))
                    .foregroundStyle(c)
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

struct StatusInfo {
    var label: String
    var color: Color
    var symbol: String

    init(_ status: String) {
        switch status {
        case "needs_input": self.init("Needs you", .orange, "hand.raised.fill")
        case "working": self.init("Working", .green, "circle.fill")
        case "starting": self.init("Starting", .gray, "circle.dotted")
        case "idle": self.init("Idle", .gray, "moon.fill")
        case "pr_open": self.init("PR open", .blue, "arrow.triangle.pull")
        case "ci_pending": self.init("CI running", .yellow, "clock.fill")
        case "ci_failed": self.init("CI failed", .red, "xmark.octagon.fill")
        case "pr_ready": self.init("Ready to merge", .accentColor, "checkmark.seal.fill")
        case "sign_off": self.init("Sign-off", .orange, "signature")
        case "done": self.init("Done", .green, "checkmark.circle.fill")
        case "exited": self.init("Stopped", .secondary, "stop.circle.fill")
        default: self.init(status.replacingOccurrences(of: "_", with: " ").capitalized, .gray, "circle")
        }
    }

    private init(_ label: String, _ color: Color, _ symbol: String) {
        self.label = label; self.color = color; self.symbol = symbol
    }
}

struct StatusPill: View {
    var status: String

    var body: some View {
        let s = StatusInfo(status)
        Label(s.label, systemImage: s.symbol)
            .font(.caption.weight(.semibold))
            .labelStyle(PillLabelStyle())
            .foregroundStyle(s.color)
            .padding(.horizontal, 8).padding(.vertical, 3)
            .background(s.color.opacity(0.14), in: Capsule())
    }
}

private struct PillLabelStyle: LabelStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack(spacing: 4) {
            configuration.icon.font(.system(size: 8, weight: .bold))
            configuration.title
        }
    }
}

struct CIBadge: View {
    var ci: String

    var body: some View {
        let (label, color, symbol): (String, Color, String) = {
            switch ci {
            case "passing": return ("Checks passed", .green, "checkmark.circle.fill")
            case "failing": return ("Checks failed", .red, "xmark.circle.fill")
            case "pending": return ("Checks running", .yellow, "clock.fill")
            default: return ("No checks", .secondary, "minus.circle")
            }
        }()
        Label(label, systemImage: symbol).font(.caption.weight(.medium)).foregroundStyle(color)
    }
}

struct MissionTag: View {
    var key: String

    var body: some View {
        Text(key)
            .font(.caption2.monospaced().weight(.semibold))
            .foregroundStyle(.secondary)
            .padding(.horizontal, 6).padding(.vertical, 2)
            .background(Color.secondary.opacity(0.12), in: RoundedRectangle(cornerRadius: 5, style: .continuous))
    }
}

// MARK: - Text

/// Claude's Markdown, as well as SwiftUI can show it inline.
struct MarkdownText: View {
    var text: String

    var body: some View {
        if let a = try? AttributedString(markdown: text,
                                         options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)) {
            Text(a)
        } else {
            Text(text)
        }
    }
}

extension Date {
    var ago: String {
        guard self > .distantPast else { return "" }
        let s = max(0, Int(-timeIntervalSinceNow))
        switch s {
        case ..<60: return "now"
        case ..<3600: return "\(s / 60)m"
        case ..<86400: return "\(s / 3600)h"
        default: return "\(s / 86400)d"
        }
    }
}

// MARK: - Cards and links

struct Card<Content: View>: View {
    @ViewBuilder var content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 10) { content }
            .padding(14)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color(.secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 18, style: .continuous))
    }
}

/// Opens a PR (or any link) in Safari, inside the app.
struct SafariView: UIViewControllerRepresentable {
    let url: URL
    func makeUIViewController(context: Context) -> SFSafariViewController { SFSafariViewController(url: url) }
    func updateUIViewController(_ vc: SFSafariViewController, context: Context) {}
}

/// A link to show in Safari, for .sheet(item:).
struct WebLink: Identifiable {
    let url: URL
    var id: String { url.absoluteString }
}

struct ErrorBanner: View {
    var text: String

    var body: some View {
        Label(text, systemImage: "wifi.exclamationmark")
            .font(.footnote)
            .foregroundStyle(.white)
            .padding(.horizontal, 14).padding(.vertical, 10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.red.opacity(0.9), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .padding(.horizontal)
    }
}
