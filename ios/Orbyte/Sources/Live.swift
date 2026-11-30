import SwiftUI
import UIKit

/// The selected computer's crew and what needs you, refreshed every few
/// seconds while the app is open.
@MainActor
final class Live: ObservableObject {
    @Published private(set) var host: Host?
    @Published private(set) var needs: [NeedItem] = []
    @Published private(set) var crew: [Agent] = []
    @Published private(set) var prs: [PRItem] = []
    @Published private(set) var error: String?
    @Published private(set) var loaded = false
    @Published var unpaired = false
    /// A screen to open once the Inbox appears (demo screenshots).
    var pendingRoute: Route?

    private weak var store: HostStore?
    private var loop: Task<Void, Never>?

    var api: API? {
        guard let host, let token = store?.token(for: host) ?? (Demo.isDemo(host) ? "demo" : nil) else { return nil }
        return API(host: host, token: token)
    }

    func attach(_ store: HostStore) { self.store = store }

    func select(_ host: Host?) {
        if host != nil, host?.id == self.host?.id {
            // The same computer again, perhaps just paired anew: start over.
            unpaired = false; error = nil
            restart()
            return
        }
        self.host = host
        needs = []; crew = []; prs = []; error = nil; loaded = false; unpaired = false
        if let host { UserDefaults.standard.set(host.id, forKey: "orbyte.selected") }
        restart()
    }

    func start() { if loop == nil { restart() } }

    func stop() {
        loop?.cancel()
        loop = nil
    }

    private func restart() {
        loop?.cancel()
        loop = Task { [weak self] in
            while !Task.isCancelled {
                await self?.refresh()
                try? await Task.sleep(nanoseconds: 3_000_000_000)
            }
        }
    }

    func refresh() async {
        guard let api else { return }
        do {
            let s = try await api.state()
            // An older computer may not list PRs yet: keep the rest working.
            let list = (try? await api.prs()) ?? prs
            guard api.host.id == host?.id else { return }
            withAnimation(.easeInOut(duration: 0.2)) {
                prs = list
                needs = s.needs
                crew = s.crew.sorted { ($0.needs ? 0 : 1, $0.name) < ($1.needs ? 0 : 1, $1.name) }
            }
            error = nil
            loaded = true
            Notifier.seen(s.needs, host: api.host)
        } catch is CancellationError {
        } catch APIError.unpaired {
            unpaired = true
            error = APIError.unpaired.localizedDescription
        } catch {
            self.error = error.localizedDescription
        }
    }

    /// Runs an action, then refreshes; returns an error message, if any.
    func act(_ work: (API) async throws -> Void) async -> String? {
        guard let api else { return "Pair this iPhone first." }
        do {
            try await work(api)
            UINotificationFeedbackGenerator().notificationOccurred(.success)
            await refresh()
            return nil
        } catch {
            UINotificationFeedbackGenerator().notificationOccurred(.error)
            await refresh()
            return error.localizedDescription
        }
    }
}

extension Live {
    static func preferred(in store: HostStore) -> Host? {
        let id = UserDefaults.standard.string(forKey: "orbyte.selected")
        return store.hosts.first { $0.id == id } ?? store.hosts.first
    }
}
