import CoreImage.CIFilterBuiltins
import Foundation
import SwiftUI

/// Sample data for screenshots and trying the app without a computer.
/// Launch arguments:
///   -demo                  sample computers and crew
///   -tab crew|settings|pair
///   -open agent:<id>:<name> | plan:<key>
///   -few                   a shorter "Needs you" list that fits one screen
///   -flow                  a request arrives after a moment; answers and
///                          approvals change what the app shows (the demo video)
enum Demo {
    static var on: Bool { ProcessInfo.processInfo.arguments.contains("-demo") }
    static var flow: Bool { ProcessInfo.processInfo.arguments.contains("-flow") }
    static var few: Bool { ProcessInfo.processInfo.arguments.contains("-few") }

    static let hosts: [Host] = [
        Host(id: "https://yash-mbp.tail3c2e.ts.net", name: "Yash's MacBook Pro",
             baseURL: URL(string: "https://yash-mbp.tail3c2e.ts.net")!, cookieName: "orbyte_phone",
             paired: Date(timeIntervalSinceNow: -12 * 86400)),
        Host(id: "https://studio.tail3c2e.ts.net", name: "Mac Studio",
             baseURL: URL(string: "https://studio.tail3c2e.ts.net")!, cookieName: "orbyte_phone",
             paired: Date(timeIntervalSinceNow: -5 * 86400)),
        Host(id: "http://192.168.29.40:7734", name: "build-box (Linux)",
             baseURL: URL(string: "http://192.168.29.40:7734")!, cookieName: "orbyte_phone",
             paired: Date(timeIntervalSinceNow: -2 * 86400)),
    ]
    static var host: Host { hosts[0] }
    static func isDemo(_ h: Host) -> Bool { on && hosts.contains { $0.id == h.id } }

    static let pairLink = "https://yash-mbp.tail3c2e.ts.net/pair?code=K7QM-4WZP"

    static func argument(_ name: String) -> String? {
        let args = ProcessInfo.processInfo.arguments
        guard let i = args.firstIndex(of: name), i + 1 < args.count else { return nil }
        return args[i + 1]
    }

    static var tab: Tab {
        switch argument("-tab") {
        case "crew": return .crew
        case "prs": return .prs
        case "settings": return .settings
        default: return .inbox
        }
    }

    static var pairing: Bool { argument("-tab") == "pair" }

    static var route: Route? {
        guard let open = argument("-open") else { return nil }
        let parts = open.split(separator: ":", maxSplits: 2).map(String.init)
        if parts.first == "plan", parts.count > 1 { return .plan(key: parts[1]) }
        if parts.first == "agent", parts.count > 2 { return .agent(id: parts[1], name: parts[2]) }
        return nil
    }

    // MARK: The scripted crew

    private final class Script {
        let lock = NSLock()
        let start = Date()
        var answered = false
        var approved = false
    }
    private static let script = Script()

    private static func with<T>(_ f: (Script) -> T) -> T {
        script.lock.lock(); defer { script.lock.unlock() }
        return f(script)
    }

    /// In the flow, Bolt's request arrives a few seconds in.
    private static var boltAsks: Bool {
        with { s in !s.answered && (!flow || Date().timeIntervalSince(s.start) > 1.5) }
    }
    private static var planOpen: Bool { with { !$0.approved } }

    static func respond(_ method: String, _ path: String) -> Data {
        if method == "POST" {
            if path.hasSuffix("/approve") { with { $0.approved = true } }
            if path.hasSuffix("/answer") { with { $0.answered = true } }
            return Data((path.hasPrefix("api/plans/") ? plan : #"{"status":"sent"}"#).utf8)
        }
        if path == "api/state" { return Data(state.utf8) }
        if path == "api/prs" { return Data(prs.utf8) }
        if path.hasPrefix("api/plans/") { return Data(plan.utf8) }
        return Data(mission.utf8)
    }

    private static func ago(_ minutes: Double) -> String {
        ISO8601DateFormatter().string(from: Date(timeIntervalSinceNow: -minutes * 60))
    }

    private static let pr318 = #"{"number":318,"title":"Retry failed webhook deliveries with backoff","url":"https://github.com/yashsrivastavv/orbyte","provider":"github","ci":"passing"}"#
    private static let pr321 = #"{"number":321,"title":"Stabilise the settlement retry test","url":"https://github.com/yashsrivastavv/orbyte","provider":"github","ci":"pending"}"#

    static var state: String {
        var needs: [String] = []
        if boltAsks {
            needs.append(#"{"kind":"permission","id":"s-bolt","name":"Bolt","role":"dev","mission":"PAY-149","text":"Bolt wants to use Bash: npm run migrate -- --env=staging","at":"\#(ago(flow ? 0 : 1))"}"#)
        }
        if planOpen {
            needs.append(#"{"kind":"plan","mission":"PAY-151","text":"Add idempotency keys to the refunds API","at":"\#(ago(6))","plan":\#(plan)}"#)
        }
        needs.append(#"{"kind":"merge","id":"s-forge","name":"Forge","role":"dev","mission":"PAY-142","text":"Retry failed webhook deliveries with backoff","at":"\#(ago(14))","pr":\#(pr318)}"#)
        if !few {
            needs.append(#"{"kind":"signoff","id":"s-pixel","name":"Pixel","role":"dev","mission":"PAY-150","text":"Paginate the ledger export","at":"\#(ago(3))","checks":["qa","review"],"signOff":{"head":"afb53fb","summary":"Done: the ledger export now pages through **10,000 rows at a time** and streams each page, so big merchants no longer time out.\n\n- `ExportLedger` takes a cursor and a page size.\n- Tests cover an empty ledger, one page, and many pages.","commits":["afb53fb Stream each page of the export","5433cf3 Page the ledger query with a cursor"],"files":[{"path":"ledger/export.go","added":88,"deleted":21},{"path":"ledger/export_test.go","added":64,"deleted":0}],"added":152,"deleted":21}}"#)
            needs.append(#"{"kind":"question","id":"s-anvil","name":"Anvil","role":"dev","mission":"PAY-147","text":"The flaky test depends on wall-clock time. Freeze the clock in the test, or make the retry window configurable?","at":"\#(ago(22))"}"#)
        }
        var crew = [
            #"{"id":"s-core","name":"Core","role":"core","status":"working","needs":false}"#,
            #"{"id":"s-bolt","name":"Bolt","role":"dev","mission":"PAY-149","repo":"payments-api","status":"\#(boltAsks ? "needs_input" : "working")","needs":\#(boltAsks)}"#,
            #"{"id":"s-forge","name":"Forge","role":"dev","mission":"PAY-142","repo":"payments-api","status":"pr_ready","needs":true,"pr":\#(pr318)}"#,
            #"{"id":"s-anvil","name":"Anvil","role":"dev","mission":"PAY-147","repo":"ledger-service","status":"needs_input","needs":true}"#,
            #"{"id":"s-sentry","name":"Sentry","role":"qa","mission":"PAY-142","repo":"payments-api","status":"working","needs":false}"#,
            #"{"id":"s-lens","name":"Lens","role":"review","mission":"PAY-147","repo":"ledger-service","status":"ci_pending","needs":false,"pr":\#(pr321)}"#,
            #"{"id":"s-pixel","name":"Pixel","role":"dev","mission":"PAY-150","repo":"web-dashboard","status":"pr_open","needs":false,"pr":{"number":57,"title":"Paginate the ledger export","url":"https://gitlab.com/acme/web-dashboard/-/merge_requests/57","provider":"gitlab","ci":"passing"}}"#,
        ]
        if !planOpen {
            crew.append(#"{"id":"s-atlas","name":"Atlas","role":"dev","mission":"PAY-151","repo":"payments-api","status":"starting","needs":false}"#)
        }
        return #"{"host":"Yash's MacBook Pro","needs":[\#(needs.joined(separator: ","))],"crew":[\#(crew.joined(separator: ","))]}"#
    }

    static var prs: String {
        func pr(_ n: Int, _ title: String, _ repo: String, _ agent: String, _ id: String, state: String = "open",
                ci: String = "passing", provider: String = "github", conflict: Bool = false, live: Bool = true, hours: Double) -> String {
            let url = provider == "gitlab" ? "https://gitlab.com/acme/\(repo)/-/merge_requests/\(n)" : "https://github.com/acme/\(repo)/pull/\(n)"
            return #"{"number":\#(n),"title":"\#(title)","url":"\#(url)","provider":"\#(provider)","state":"\#(state)","ci":"\#(ci)","conflict":\#(conflict),"repo":"\#(repo)","agent":"\#(agent)","agentId":"\#(id)","role":"dev","live":\#(live),"at":"\#(ago(hours * 60))"}"#
        }
        let list = [
            pr(324, "Move settlement reports to the new ledger tables", "payments-api", "Bolt", "s-bolt", ci: "failing", hours: 0.3),
            pr(318, "Retry failed webhook deliveries with backoff", "payments-api", "Forge", "s-forge", hours: 0.25),
            pr(321, "Stabilise the settlement retry test", "ledger-service", "Lens", "s-lens", ci: "pending", hours: 0.6),
            pr(57, "Paginate the ledger export", "web-dashboard", "Pixel", "s-pixel", ci: "passing", provider: "gitlab", conflict: true, hours: 3),
            pr(312, "Add a refund audit log", "payments-api", "Forge", "s-forge", state: "merged", live: false, hours: 26),
            pr(55, "Show payout status on the dashboard", "web-dashboard", "Pixel", "s-pixel", state: "merged", provider: "gitlab", live: false, hours: 30),
            pr(309, "Cache settlement totals in Redis", "ledger-service", "Bolt", "s-bolt", state: "closed", live: false, hours: 52),
        ]
        return #"{"prs":[\#(list.joined(separator: ","))]}"#
    }

    static var plan: String {
        let approved = !planOpen
        return """
        {"key":"PAY-151","summary":"Add **idempotency keys** to `POST /refunds` so a retried request never refunds twice. Store keys for 24 hours in Postgres, return the first response for repeats, and cover it with tests.","status":"\(approved ? "approved" : "proposed")","repo":"payments-api","tasks":[
          {"id":"t1","role":"dev","title":"Add the idempotency_keys table and repository","prompt":"Create a migration for idempotency_keys (key, request hash, response, created_at) with a 24h expiry job.","status":"\(approved ? "running" : "pending")"},
          {"id":"t2","role":"dev","title":"Check keys in the refunds handler","prompt":"Read the Idempotency-Key header, replay the stored response for repeats, 409 on a different body.","dependsOn":["t1"],"status":"pending"},
          {"id":"t3","role":"qa","title":"Test repeats, conflicts and expiry","prompt":"Integration tests for a repeat, a conflicting body, and an expired key.","dependsOn":["t2"],"status":"pending"},
          {"id":"t4","role":"review","title":"Review the change","prompt":"Review for races between two concurrent requests with one key.","dependsOn":["t3"],"status":"pending"}
        ]}
        """
    }

    static var mission: String {
        let asks = boltAsks
        let last = asks
            ? #"{"kind":"tool","tool":"Bash","input":"npm run migrate -- --env=staging","done":false}"#
            : #"{"kind":"tool","tool":"Bash","input":"npm run migrate -- --env=staging","result":"Backfilled 90 days (41,208 rows) in 6.2s","done":true}"#
        return """
        {"agent":{"id":"s-bolt","name":"Bolt","role":"dev","mission":"PAY-149","repo":"payments-api","status":"\(asks ? "needs_input" : "working")","needs":\(asks)},
         "title":"PAY-149: Move settlement reports to the new ledger tables","attention":"\(asks ? "Bolt wants to use Bash: npm run migrate -- --env=staging" : "")","activity":"\(asks ? "blocked" : "working")","chat":[
          {"kind":"user","from":"Orbyte","text":"PAY-149: Move settlement reports to the new ledger tables. Work in your worktree and open a PR when tests pass."},
          {"kind":"assistant","text":"I'll start by finding where settlement reports read from the **old** `settlements` table."},
          {"kind":"tool","tool":"Grep","input":"FROM settlements","result":"src/reports/settlement.ts:41\\nsrc/reports/daily.ts:18","done":true},
          {"kind":"tool","tool":"Read","input":"src/reports/settlement.ts","result":"export async function settlementReport(day: Date) {…","done":true},
          {"kind":"assistant","text":"Two queries need to move. I've rewritten both against `ledger_entries` and added a migration that backfills the last 90 days."},
          {"kind":"tool","tool":"Edit","input":"src/reports/settlement.ts","result":"Updated 2 queries","done":true},
          {"kind":"user","from":"You","text":"Keep the old table readable for a week so finance can compare."},
          {"kind":"assistant","text":"Done: the old table stays, and reports read from the ledger. Next I need to run the migration on staging to check the backfill."},
          \(last)
        ]}
        """
    }
}

/// Stands in for the camera on the pairing screen in demo mode (the
/// simulator has none): the QR code as it looks on the computer's screen.
struct DemoCamera: View {
    var body: some View {
        ZStack {
            LinearGradient(colors: [Color(white: 0.2), Color(white: 0.06)], startPoint: .top, endPoint: .bottom)
            RoundedRectangle(cornerRadius: 12)
                .fill(Color(white: 0.12))
                .frame(width: 300, height: 260)
                .blur(radius: 2)
            if let qr = DemoCamera.qrImage(Demo.pairLink) {
                Image(uiImage: qr)
                    .interpolation(.none)
                    .resizable()
                    .frame(width: 170, height: 170)
                    .padding(12)
                    .background(Color.white, in: RoundedRectangle(cornerRadius: 6))
            }
        }
        .rotation3DEffect(.degrees(6), axis: (x: 1, y: 0.3, z: 0))
        .accessibilityHidden(true)
    }

    static func qrImage(_ text: String) -> UIImage? {
        let f = CIFilter.qrCodeGenerator()
        f.message = Data(text.utf8)
        f.correctionLevel = "M"
        guard let out = f.outputImage,
              let cg = CIContext().createCGImage(out, from: out.extent) else { return nil }
        return UIImage(cgImage: cg)
    }
}
