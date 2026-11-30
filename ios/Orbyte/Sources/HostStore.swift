import Foundation
import Security

/// A computer this phone is paired with.
struct Host: Identifiable, Codable, Hashable {
    var id: String          // the base URL, which is unique per computer
    var name: String        // the computer's name, as it reported it
    var baseURL: URL        // http(s)://address of its phone app
    var cookieName: String  // the device cookie's name (orbyte_phone)
    var paired: Date
}

/// The paired computers. Names and addresses live in UserDefaults; each
/// device token lives in the Keychain, readable only after first unlock.
@MainActor
final class HostStore: ObservableObject {
    @Published private(set) var hosts: [Host] = []
    nonisolated private static let key = "orbyte.hosts"

    init() {
        hosts = HostStore.saved()
    }

    /// The saved computers, readable from any thread (background refresh).
    nonisolated static func saved() -> [Host] {
        guard let data = UserDefaults.standard.data(forKey: key),
              let hosts = try? JSONDecoder().decode([Host].self, from: data) else { return [] }
        return hosts
    }

    func add(_ host: Host, token: String) {
        Keychain.set(token, for: host.id)
        hosts.removeAll { $0.id == host.id }
        hosts.append(host)
        save()
    }

    func remove(_ host: Host) {
        Keychain.delete(host.id)
        hosts.removeAll { $0.id == host.id }
        save()
    }

    func token(for host: Host) -> String? { Keychain.get(host.id) }

    private func save() {
        if let data = try? JSONEncoder().encode(hosts) {
            UserDefaults.standard.set(data, forKey: HostStore.key)
        }
    }
}

enum Keychain {
    private static let service = "dev.orbyte.phone"

    static func set(_ value: String, for account: String) {
        delete(account)
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
            kSecValueData as String: Data(value.utf8),
        ]
        SecItemAdd(query as CFDictionary, nil)
    }

    static func get(_ account: String) -> String? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var out: AnyObject?
        guard SecItemCopyMatching(query as CFDictionary, &out) == errSecSuccess,
              let data = out as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    static func delete(_ account: String) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
        SecItemDelete(query as CFDictionary)
    }
}
