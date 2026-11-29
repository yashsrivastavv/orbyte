import Foundation

// MARK: - What the computer sends (internal/daemon/phone.go)

struct PullRequest: Decodable, Hashable {
    var number: Int
    var title: String
    var url: String
    var provider: String
    var ci: String   // none | pending | passing | failing
}

struct PlanTask: Decodable, Hashable, Identifiable {
    var id: String
    var role: String
    var title: String
    var prompt: String
    var dependsOn: [String]?
    var status: String   // pending | running | done | failed
    var session: String?
    var note: String?
}

struct Plan: Decodable, Hashable {
    var key: String
    var summary: String
    var status: String   // drafting | proposed | approved | done | failed | rejected
    var repo: String
    var tasks: [PlanTask]?
}

/// One thing waiting on you.
struct NeedItem: Decodable, Hashable, Identifiable {
    var kind: String     // permission | question | plan | merge
    var id: String?
    var name: String?
    var role: String?
    var mission: String?
    var text: String
    var at: Date?
    var pr: PullRequest?
    var plan: Plan?

    /// Stable across refreshes, so lists animate instead of flashing.
    var stableID: String { kind + ":" + (id ?? plan?.key ?? mission ?? text) }
}

struct Agent: Decodable, Hashable, Identifiable {
    var id: String
    var name: String
    var role: String
    var mission: String?
    var status: String
    var needs: Bool
    var pr: PullRequest?
}

struct CrewState: Decodable {
    var needs: [NeedItem]
    var crew: [Agent]
    var host: String?
}

struct ChatItem: Decodable, Hashable {
    var kind: String     // user | assistant | tool | note
    var text: String?
    var tool: String?
    var input: String?
    var result: String?
    var error: Bool?
    var done: Bool?
    var at: Date?
    var from: String?
}

struct Mission: Decodable {
    var agent: Agent
    var title: String?
    var attention: String?
    var activity: String?
    var chat: [ChatItem]
}

// MARK: - Client

enum APIError: LocalizedError {
    case unpaired
    case unreachable(String)
    case server(String)

    var errorDescription: String? {
        switch self {
        case .unpaired: return "This computer no longer knows this iPhone. Pair it again."
        case .unreachable(let host): return "Can't reach \(host). Is ORBYTE running, with its phone app on, and is this iPhone on the same Wi-Fi or Tailscale network?"
        case .server(let message): return message
        }
    }
}

/// Talks to one paired computer's phone app with this phone's device token.
struct API {
    let host: Host
    let token: String

    private static let session: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.httpShouldSetCookies = false        // the token goes in by hand, below
        c.httpCookieAcceptPolicy = .never
        c.timeoutIntervalForRequest = 12
        c.waitsForConnectivity = false
        c.requestCachePolicy = .reloadIgnoringLocalCacheData
        return URLSession(configuration: c)
    }()

    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        let precise = ISO8601DateFormatter()
        precise.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        d.dateDecodingStrategy = .custom { dec in
            let s = try dec.singleValueContainer().decode(String.self)
            if let t = precise.date(from: s) ?? plain.date(from: s) {
                // Go's zero time means "unknown".
                return t.timeIntervalSince1970 < 0 ? .distantPast : t
            }
            return .distantPast
        }
        return d
    }()

    private struct ErrorBody: Decodable { var error: String? }

    private func request(_ method: String, _ path: String, body: [String: String]? = nil) async throws -> Data {
        if host.baseURL.host == Demo.hostName {
            try await Task.sleep(nanoseconds: 150_000_000)
            return Demo.respond(method, path)
        }
        var req = URLRequest(url: host.baseURL.appendingPathComponent(path))
        req.httpMethod = method
        req.setValue("\(host.cookieName)=\(token)", forHTTPHeaderField: "Cookie")
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let data: Data
        let resp: URLResponse
        do {
            (data, resp) = try await API.session.data(for: req)
        } catch is CancellationError {
            throw CancellationError()
        } catch let e as URLError where e.code == .cancelled {
            throw CancellationError()
        } catch {
            throw APIError.unreachable(host.name)
        }
        guard let http = resp as? HTTPURLResponse else { throw APIError.unreachable(host.name) }
        if http.statusCode == 401 { throw APIError.unpaired }
        guard (200..<300).contains(http.statusCode) else {
            let msg = (try? JSONDecoder().decode(ErrorBody.self, from: data))?.error
            throw APIError.server(msg ?? "\(host.name) answered \(http.statusCode).")
        }
        return data
    }

    private func get<T: Decodable>(_ path: String) async throws -> T {
        try API.decoder.decode(T.self, from: try await request("GET", path))
    }

    func state() async throws -> CrewState { try await get("api/state") }
    func mission(_ id: String) async throws -> Mission { try await get("api/missions/\(id)") }
    func plan(_ key: String) async throws -> Plan { try await get("api/plans/\(key)") }

    func answer(_ id: String, choice: String) async throws {
        _ = try await request("POST", "api/missions/\(id)/answer", body: ["choice": choice])
    }

    func send(_ id: String, text: String) async throws {
        _ = try await request("POST", "api/missions/\(id)/send", body: ["text": text])
    }

    func approve(_ key: String) async throws -> Plan {
        try API.decoder.decode(Plan.self, from: try await request("POST", "api/plans/\(key)/approve", body: [:]))
    }

    func revise(_ key: String, feedback: String) async throws -> Plan {
        try API.decoder.decode(Plan.self, from: try await request("POST", "api/plans/\(key)/revise", body: ["feedback": feedback]))
    }
}
