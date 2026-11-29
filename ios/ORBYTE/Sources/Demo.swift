import Foundation

/// Sample data for screenshots and trying the app without a computer:
/// launch with the argument -demo (and optionally -tab crew|settings,
/// -open agent:<id>:<name> or -open plan:<key>).
enum Demo {
    static let hostName = "demo.orbyte.local"
    static var on: Bool { ProcessInfo.processInfo.arguments.contains("-demo") }

    static let host = Host(id: "http://demo.orbyte.local", name: "Yash's MacBook Pro",
                           baseURL: URL(string: "http://demo.orbyte.local")!, cookieName: "orbyte_phone",
                           paired: Date(timeIntervalSinceNow: -3 * 86400))

    static func argument(_ name: String) -> String? {
        let args = ProcessInfo.processInfo.arguments
        guard let i = args.firstIndex(of: name), i + 1 < args.count else { return nil }
        return args[i + 1]
    }

    static var tab: Tab {
        switch argument("-tab") {
        case "crew": return .crew
        case "settings": return .settings
        default: return .inbox
        }
    }

    static var route: Route? {
        guard let open = argument("-open") else { return nil }
        let parts = open.split(separator: ":", maxSplits: 2).map(String.init)
        if parts.first == "plan", parts.count > 1 { return .plan(key: parts[1]) }
        if parts.first == "agent", parts.count > 2 { return .agent(id: parts[1], name: parts[2]) }
        return nil
    }

    static func respond(_ method: String, _ path: String) -> Data {
        if method == "POST" {
            return Data((path.hasPrefix("api/plans/") ? plan : #"{"status":"sent"}"#).utf8)
        }
        if path == "api/state" { return Data(state.utf8) }
        if path.hasPrefix("api/plans/") { return Data(plan.utf8) }
        return Data(mission.utf8)
    }

    private static func ago(_ minutes: Double) -> String {
        let f = ISO8601DateFormatter()
        return f.string(from: Date(timeIntervalSinceNow: -minutes * 60))
    }

    static var state: String {
        """
        {"host":"Yash's MacBook Pro","needs":[
          {"kind":"permission","id":"s-bolt","name":"Bolt","role":"dev","mission":"PAY-149","text":"Bolt wants to use Bash: npm run migrate -- --env=staging","at":"\(ago(1))"},
          {"kind":"plan","mission":"PAY-151","text":"Add idempotency keys to the refunds API","at":"\(ago(6))","plan":\(plan)},
          {"kind":"merge","id":"s-forge","name":"Forge","role":"dev","mission":"PAY-142","text":"Retry failed webhook deliveries with backoff","at":"\(ago(14))","pr":{"number":318,"title":"Retry failed webhook deliveries with backoff","url":"https://github.com/yashsrivastavv/orbyte","provider":"github","ci":"passing"}},
          {"kind":"question","id":"s-anvil","name":"Anvil","role":"dev","mission":"PAY-147","text":"The flaky test depends on wall-clock time. Freeze the clock in the test, or make the retry window configurable?","at":"\(ago(22))"}
        ],"crew":[
          {"id":"s-core","name":"Core","role":"core","status":"working","needs":false},
          {"id":"s-bolt","name":"Bolt","role":"dev","mission":"PAY-149","status":"needs_input","needs":true},
          {"id":"s-forge","name":"Forge","role":"dev","mission":"PAY-142","status":"pr_ready","needs":true,"pr":{"number":318,"title":"Retry failed webhook deliveries with backoff","url":"https://github.com/yashsrivastavv/orbyte","provider":"github","ci":"passing"}},
          {"id":"s-anvil","name":"Anvil","role":"dev","mission":"PAY-147","status":"needs_input","needs":true},
          {"id":"s-sentry","name":"Sentry","role":"qa","mission":"PAY-142","status":"working","needs":false},
          {"id":"s-lens","name":"Lens","role":"review","mission":"PAY-147","status":"ci_pending","needs":false,"pr":{"number":321,"title":"Stabilise the settlement retry test","url":"https://github.com/yashsrivastavv/orbyte","provider":"github","ci":"pending"}}
        ]}
        """
    }

    static var plan: String {
        """
        {"key":"PAY-151","summary":"Add **idempotency keys** to `POST /refunds` so a retried request never refunds twice. Store keys for 24 hours in Postgres, return the first response for repeats, and cover it with tests.","status":"proposed","repo":"payments-api","tasks":[
          {"id":"t1","role":"dev","title":"Add the idempotency_keys table and repository","prompt":"Create a migration for idempotency_keys (key, request hash, response, created_at) with a 24h expiry job.","status":"pending"},
          {"id":"t2","role":"dev","title":"Check keys in the refunds handler","prompt":"Read the Idempotency-Key header, replay the stored response for repeats, 409 on a different body.","dependsOn":["t1"],"status":"pending"},
          {"id":"t3","role":"qa","title":"Test repeats, conflicts and expiry","prompt":"Integration tests for a repeat, a conflicting body, and an expired key.","dependsOn":["t2"],"status":"pending"},
          {"id":"t4","role":"review","title":"Review the change","prompt":"Review for races between two concurrent requests with one key.","dependsOn":["t3"],"status":"pending"}
        ]}
        """
    }

    static var mission: String {
        """
        {"agent":{"id":"s-bolt","name":"Bolt","role":"dev","mission":"PAY-149","status":"needs_input","needs":true},
         "title":"PAY-149: Move settlement reports to the new ledger tables","attention":"Bolt wants to use Bash: npm run migrate -- --env=staging","activity":"blocked","chat":[
          {"kind":"user","from":"ORBYTE","text":"PAY-149: Move settlement reports to the new ledger tables. Work in your worktree and open a PR when tests pass."},
          {"kind":"assistant","text":"I'll start by finding where settlement reports read from the **old** `settlements` table."},
          {"kind":"tool","tool":"Grep","input":"FROM settlements","result":"src/reports/settlement.ts:41\\nsrc/reports/daily.ts:18","done":true},
          {"kind":"tool","tool":"Read","input":"src/reports/settlement.ts","result":"export async function settlementReport(day: Date) {…","done":true},
          {"kind":"assistant","text":"Two queries need to move. I've rewritten both against `ledger_entries` and added a migration that backfills the last 90 days."},
          {"kind":"tool","tool":"Edit","input":"src/reports/settlement.ts","result":"Updated 2 queries","done":true},
          {"kind":"user","from":"You","text":"Keep the old table readable for a week so finance can compare."},
          {"kind":"assistant","text":"Done: the old table stays, and reports read from the ledger. Next I need to run the migration on staging to check the backfill."},
          {"kind":"tool","tool":"Bash","input":"npm run migrate -- --env=staging","done":false}
        ]}
        """
    }
}
