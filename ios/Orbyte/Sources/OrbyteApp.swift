import SwiftUI
import UserNotifications

/// Orbyte for iPhone: a native client for the Orbyte app on your computers.
/// Pair by scanning the QR code in Orbyte › Settings › Phone. The device
/// token stays in the Keychain; the app talks to the computer's phone API.
@main
struct OrbyteApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    @StateObject private var store = HostStore()
    @StateObject private var live = Live()
    @Environment(\.scenePhase) private var phase
    @AppStorage("orbyte.appearance") private var appearance = "system"

    var body: some Scene {
        WindowGroup {
            RootView()
                .environmentObject(store)
                .environmentObject(live)
                .tint(Color("AccentColor"))
                .preferredColorScheme(appearance == "light" ? .light : appearance == "dark" ? .dark : nil)
        }
        .onChange(of: phase) { p in
            switch p {
            case .active: live.start()
            case .background:
                live.stop()
                Notifier.schedule()
            default: break
            }
        }
        .backgroundTask(.appRefresh(Notifier.refreshID)) {
            await Notifier.backgroundCheck()
        }
    }
}

/// Shows Orbyte's notifications as banners even while the app is open.
final class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    func application(_ application: UIApplication,
                     didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        return true
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .list, .sound])
    }
}

enum Tab: Hashable { case inbox, crew, prs, settings }

struct RootView: View {
    @EnvironmentObject var store: HostStore
    @EnvironmentObject var live: Live
    @State private var tab: Tab = .inbox
    @State private var pairing = false

    var body: some View {
        Group {
            if store.hosts.isEmpty {
                Welcome { pairing = true }
            } else {
                TabView(selection: $tab) {
                    InboxView()
                        .tabItem { Label("Needs you", systemImage: "tray.full.fill") }
                        .badge(live.needs.count)
                        .tag(Tab.inbox)
                    CrewView()
                        .tabItem { Label("Crew", systemImage: "person.3.fill") }
                        .tag(Tab.crew)
                    PRsView()
                        .tabItem { Label("PRs", systemImage: "arrow.triangle.pull") }
                        .badge(live.prs.filter { $0.stage == .ready }.count)
                        .tag(Tab.prs)
                    SettingsView(pairing: $pairing)
                        .tabItem { Label("Settings", systemImage: "gearshape.fill") }
                        .tag(Tab.settings)
                }
            }
        }
        .sheet(isPresented: $pairing) {
            PairSheet { host in
                pairing = false
                live.select(host)
                tab = .inbox
                Notifier.requestPermission()
            }
            .environmentObject(store)
        }
        .alert("Pair again", isPresented: $live.unpaired) {
            Button("Scan code") { pairing = true }
            Button("Later", role: .cancel) {}
        } message: {
            Text("\(live.host?.name ?? "This computer") no longer knows this iPhone. Scan a new pairing code from Orbyte › Settings › Phone.")
        }
        .onAppear {
            if Demo.on {
                for h in Demo.hosts where !store.hosts.contains(where: { $0.id == h.id }) {
                    store.add(h, token: "demo")
                }
                tab = Demo.tab
                live.pendingRoute = Demo.route
                if Demo.pairing { pairing = true }
            }
            live.attach(store)
            if live.host == nil { live.select(Live.preferred(in: store)) }
            live.start()
        }
        .onOpenURL { url in
            // orbyte://pair?url=<link> or a pairing link opened with the app
            guard let link = Pairing.link(from: url.absoluteString) else { return }
            Task {
                if let host = try? await Pairing.pair(link, store: store) {
                    live.select(host)
                    tab = .inbox
                }
            }
        }
    }
}

/// First run: nothing paired yet.
private struct Welcome: View {
    var onPair: () -> Void

    var body: some View {
        VStack(spacing: 22) {
            Spacer()
            // The app's own logo (a copy of the app icon; the icon itself can't be drawn).
            Image("AppLogo")
                .resizable()
                .interpolation(.high)
                .frame(width: 96, height: 96)
                .clipShape(RoundedRectangle(cornerRadius: 22, style: .continuous))
                .shadow(color: Color.accentColor.opacity(0.25), radius: 18, y: 6)
                .accessibilityHidden(true)
            VStack(spacing: 8) {
                Text("Orbyte").font(.largeTitle.weight(.bold))
                Text("Your agent crew, in your pocket.").font(.title3).foregroundStyle(.secondary)
            }
            VStack(alignment: .leading, spacing: 14) {
                Point(symbol: "hand.raised.fill", text: "Allow or deny what agents want to run")
                Point(symbol: "list.bullet.rectangle", text: "Review and approve Core's plans")
                Point(symbol: "bubble.left.and.bubble.right.fill", text: "Read and answer every agent's conversation")
                Point(symbol: "arrow.triangle.pull", text: "Open PRs when they're ready to merge")
            }
            .padding(.top, 8)
            Spacer()
            VStack(spacing: 10) {
                Button(action: onPair) {
                    Label("Scan the pairing code", systemImage: "qrcode.viewfinder").frame(maxWidth: .infinity)
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
                Text("On your computer: Orbyte › Settings › Phone › Turn on and pair")
                    .font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center)
            }
        }
        .padding(28)
    }

    private struct Point: View {
        var symbol: String
        var text: String
        var body: some View {
            HStack(spacing: 14) {
                Image(systemName: symbol).foregroundStyle(Color.accentColor).frame(width: 26)
                Text(text).font(.body)
            }
        }
    }
}
