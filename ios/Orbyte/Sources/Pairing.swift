import Foundation
import UIKit

/// Pairing with a computer: the QR code in Orbyte › Settings › Phone holds
/// the link http(s)://<address>/pair?code=ABCD-EFGH. The app sends the code
/// back with this phone's name and gets a device token, which it keeps in
/// the Keychain.
enum Pairing {
    struct Link {
        var base: URL
        var code: String
    }

    enum Failure: LocalizedError {
        case notALink
        case refused(String)
        case badAnswer

        var errorDescription: String? {
            switch self {
            case .notALink: return "That isn't an Orbyte pairing code. Scan the QR code in Orbyte › Settings › Phone on your computer."
            case .refused(let why): return why
            case .badAnswer: return "Your computer answered in a way this app doesn't understand. Update Orbyte on the computer."
            }
        }
    }

    /// Reads a scanned or pasted pairing link (also orbyte://pair?url=<link>).
    static func link(from text: String) -> Link? {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard var comps = URLComponents(string: trimmed) else { return nil }
        if comps.scheme == "orbyte",
           let inner = comps.queryItems?.first(where: { $0.name == "url" })?.value,
           let innerComps = URLComponents(string: inner) {
            comps = innerComps
        }
        guard let scheme = comps.scheme?.lowercased(), scheme == "http" || scheme == "https",
              comps.host != nil, comps.path == "/pair",
              let code = comps.queryItems?.first(where: { $0.name == "code" })?.value, !code.isEmpty
        else { return nil }
        var base = URLComponents()
        base.scheme = scheme
        base.host = comps.host
        base.port = comps.port
        guard let url = base.url else { return nil }
        return Link(base: url, code: code)
    }

    private struct Answer: Decodable {
        var status: String?
        var token: String?
        var cookie: String?
        var host: String?
        var error: String?
    }

    /// Pairs with the computer behind link and remembers it.
    @MainActor
    static func pair(_ link: Link, store: HostStore) async throws -> Host {
        var req = URLRequest(url: link.base.appendingPathComponent("pair"))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.timeoutInterval = 15
        let body: [String: String] = ["code": link.code, "name": UIDevice.current.name, "client": "ios"]
        req.httpBody = try JSONSerialization.data(withJSONObject: body)
        let (data, resp) = try await URLSession.shared.data(for: req)
        let answer = try? JSONDecoder().decode(Answer.self, from: data)
        guard let http = resp as? HTTPURLResponse else { throw Failure.badAnswer }
        guard http.statusCode == 200 else {
            throw Failure.refused(answer?.error ?? "Pairing was refused (\(http.statusCode)). Make a new code in Settings on your computer.")
        }
        guard let token = answer?.token, let cookie = answer?.cookie else { throw Failure.badAnswer }
        let host = Host(id: link.base.absoluteString,
                        name: answer?.host ?? link.base.host ?? "Computer",
                        baseURL: link.base, cookieName: cookie, paired: Date())
        store.add(host, token: token)
        return host
    }
}
