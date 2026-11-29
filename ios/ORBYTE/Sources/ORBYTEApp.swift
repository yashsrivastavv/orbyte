import SwiftUI

/// ORBYTE for iPhone: a thin client for the ORBYTE app on your computers.
/// Pair by scanning the QR code in ORBYTE › Settings › Phone; each paired
/// computer opens its phone app (what needs you, missions, plans) in a web
/// view that carries the device token kept in the Keychain.
@main
struct ORBYTEApp: App {
    @StateObject private var store = HostStore()

    var body: some Scene {
        WindowGroup {
            RootView()
                .environmentObject(store)
                .tint(Color("AccentColor"))
        }
    }
}

struct RootView: View {
    @EnvironmentObject var store: HostStore
    @State private var path: [Host] = []
    @State private var scanning = false

    var body: some View {
        NavigationStack(path: $path) {
            HostListView(scanning: $scanning)
                .navigationDestination(for: Host.self) { host in
                    HostScreen(host: host) {
                        // The computer forgot this phone: drop it and scan again.
                        store.remove(host)
                        path.removeAll()
                        scanning = true
                    }
                }
        }
        .sheet(isPresented: $scanning) {
            PairSheet { host in
                scanning = false
                path = [host]
            }
            .environmentObject(store)
        }
        .onAppear {
            if store.hosts.count == 1, path.isEmpty {
                path = [store.hosts[0]]
            } else if store.hosts.isEmpty {
                scanning = true
            }
        }
        .onOpenURL { url in
            // orbyte://pair?url=<link> or a pasted pairing link
            if let link = Pairing.link(from: url.absoluteString) {
                Task {
                    if let host = try? await Pairing.pair(link, store: store) { path = [host] }
                }
            }
        }
    }
}
