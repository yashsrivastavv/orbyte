import SwiftUI
import UserNotifications

/// Paired computers, notifications, and about.
struct SettingsView: View {
    @EnvironmentObject var store: HostStore
    @EnvironmentObject var live: Live
    @Binding var pairing: Bool
    @State private var notifications: UNAuthorizationStatus = .notDetermined
    @State private var forget: Host?
    @AppStorage("orbyte.appearance") private var appearance = "system"
    @State private var testResult: String?
    @State private var testing = false

    var body: some View {
        NavigationStack {
            List {
                Section {
                    ForEach(store.hosts) { h in
                        Button { live.select(h) } label: {
                            HStack(spacing: 12) {
                                Image(systemName: "laptopcomputer")
                                    .font(.title3)
                                    .foregroundStyle(Color.secondary)
                                    .frame(width: 32)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(h.name).font(.body.weight(.medium)).foregroundStyle(Color.primary)
                                    Text(h.baseURL.absoluteString).font(.caption.monospaced()).foregroundStyle(Color.secondary)
                                    Text("Paired \(h.paired.formatted(date: .abbreviated, time: .omitted))")
                                        .font(.caption2).foregroundStyle(Color.secondary)
                                }
                                Spacer()
                                if h.id == live.host?.id {
                                    Image(systemName: "checkmark").font(.body.weight(.semibold)).foregroundStyle(Color.accentColor)
                                }
                            }
                        }
                        .swipeActions {
                            Button("Forget", role: .destructive) { forget = h }
                                .tint(.red)
                        }
                    }
                    Button { pairing = true } label: {
                        Label { Text("Pair a computer").foregroundStyle(Color.primary) } icon: {
                            Image(systemName: "qrcode.viewfinder").foregroundStyle(Color.accentColor)
                        }
                    }
                } header: {
                    Text("Computers")
                } footer: {
                    Text("Swipe left to forget a computer. To remove this iPhone everywhere, also remove it in Orbyte › Settings › Phone on the computer.")
                }

                Section {
                    switch notifications {
                    case .authorized, .provisional, .ephemeral:
                        Label("On", systemImage: "bell.badge.fill").foregroundStyle(.green)
                        Button {
                            sendTest()
                        } label: {
                            HStack {
                                Label { Text("Send a test notification").foregroundStyle(Color.primary) } icon: {
                                    Image(systemName: "paperplane").foregroundStyle(Color.accentColor)
                                }
                                Spacer()
                                if testing { ProgressView() }
                            }
                        }
                        .disabled(testing)
                        if let testResult {
                            Text(testResult).font(.footnote).foregroundStyle(Color.secondary)
                        }
                    case .denied:
                        Button {
                            if let url = URL(string: UIApplication.openSettingsURLString) { UIApplication.shared.open(url) }
                        } label: {
                            Label { Text("Off: turn them on in iOS Settings").foregroundStyle(Color.primary) } icon: {
                                Image(systemName: "bell.slash").foregroundStyle(Color.secondary)
                            }
                        }
                    default:
                        Button {
                            Notifier.requestPermission()
                            Task { try? await Task.sleep(nanoseconds: 800_000_000); await check() }
                        } label: {
                            Label { Text("Turn on notifications").foregroundStyle(Color.primary) } icon: {
                                Image(systemName: "bell").foregroundStyle(Color.accentColor)
                            }
                        }
                    }
                } header: {
                    Text("Notifications")
                } footer: {
                    Text("iOS checks your computers now and then in the background and tells you what's new. For instant alerts, also set up ntfy on the computer (README › Notifications).")
                }

                Section {
                    Picker("Appearance", selection: $appearance) {
                        Text("System").tag("system")
                        Text("Light").tag("light")
                        Text("Dark").tag("dark")
                    }
                    .pickerStyle(.segmented)
                } header: {
                    Text("Appearance")
                }

                Section("About") {
                    LabeledContent("Version", value: Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "")
                    Link(destination: URL(string: "https://getorbyte.dev")!) {
                        HStack {
                            Label { Text("getorbyte.dev").foregroundStyle(Color.primary) } icon: {
                                Image(systemName: "globe").foregroundStyle(Color.secondary)
                            }
                            Spacer()
                            Image(systemName: "arrow.up.right").font(.caption.weight(.semibold)).foregroundStyle(Color.secondary)
                        }
                    }
                    Link(destination: URL(string: "https://github.com/yashsrivastavv/orbyte")!) {
                        HStack {
                            Label { Text("Orbyte on GitHub").foregroundStyle(Color.primary) } icon: {
                                Image(systemName: "chevron.left.forwardslash.chevron.right").foregroundStyle(Color.secondary)
                            }
                            Spacer()
                            Image(systemName: "arrow.up.right").font(.caption.weight(.semibold)).foregroundStyle(Color.secondary)
                        }
                    }
                }
            }
            .listStyle(.insetGrouped)
            .navigationTitle("Settings")
            .task { await check() }
            .confirmationDialog("Forget \(forget?.name ?? "this computer")?", isPresented: Binding(
                get: { forget != nil }, set: { if !$0 { forget = nil } }
            ), titleVisibility: .visible) {
                Button("Forget", role: .destructive) {
                    if let h = forget {
                        store.remove(h)
                        if live.host?.id == h.id { live.select(store.hosts.first) }
                    }
                    forget = nil
                }
            } message: {
                Text("This iPhone stops getting its updates. You can pair again any time.")
            }
        }
    }

    /// A notification from this iPhone in 5 seconds (lock the phone or switch
    /// apps to see it), and one from the computer through its own channels.
    private func sendTest() {
        Notifier.sendTest()
        testing = true
        testResult = nil
        Task {
            var lines = ["This iPhone: a test arrives in 5 seconds. Lock the phone or switch apps to see it as a banner."]
            if let api = live.api {
                do {
                    let r = try await api.testNotification()
                    let ntfy = r["ntfy"] ?? "off"
                    lines.append(ntfy == "sent" ? "\(api.host.name): sent through ntfy too, so it should also arrive in the ntfy app."
                                 : ntfy == "off" ? "\(api.host.name): ntfy is not set up, so instant alerts only reach this app when it checks in."
                                 : "\(api.host.name): ntfy failed: \(ntfy)")
                } catch {
                    lines.append("\(api.host.name): \(error.localizedDescription)")
                }
            }
            testResult = lines.joined(separator: "\n")
            testing = false
        }
    }

    private func check() async {
        notifications = await UNUserNotificationCenter.current().notificationSettings().authorizationStatus
    }
}
