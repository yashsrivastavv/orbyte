import SwiftUI
import WebKit

/// The paired computers.
struct HostListView: View {
    @EnvironmentObject var store: HostStore
    @Binding var scanning: Bool

    var body: some View {
        List {
            if store.hosts.isEmpty {
                Section {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("No computers yet").font(.headline)
                        Text("Pair this iPhone with the ORBYTE app on your computer to answer agents, review plans and open merges from here.")
                            .foregroundStyle(.secondary)
                        Button("Scan the pairing code") { scanning = true }
                            .buttonStyle(.borderedProminent)
                            .padding(.top, 4)
                    }
                    .padding(.vertical, 6)
                }
            }
            Section(store.hosts.isEmpty ? "" : "Computers") {
                ForEach(store.hosts) { host in
                    NavigationLink(value: host) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(host.name).font(.body.weight(.medium))
                            Text(host.baseURL.host ?? host.baseURL.absoluteString)
                                .font(.footnote.monospaced())
                                .foregroundStyle(.secondary)
                        }
                    }
                }
                .onDelete { idx in idx.map { store.hosts[$0] }.forEach(store.remove) }
            }
        }
        .navigationTitle("ORBYTE")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button { scanning = true } label: { Label("Pair a computer", systemImage: "qrcode.viewfinder") }
            }
        }
    }
}

/// One computer's phone app, signed in with this phone's device token.
struct HostScreen: View {
    @EnvironmentObject var store: HostStore
    let host: Host
    var onUnpaired: () -> Void

    var body: some View {
        HostWebView(host: host, token: store.token(for: host) ?? "", onUnpaired: onUnpaired)
            .ignoresSafeArea(edges: .bottom)
            .navigationTitle(host.name)
            .navigationBarTitleDisplayMode(.inline)
    }
}

struct HostWebView: UIViewRepresentable {
    let host: Host
    let token: String
    var onUnpaired: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .default()
        config.userContentController.add(context.coordinator, name: "orbyte")
        let web = WKWebView(frame: .zero, configuration: config)
        context.coordinator.web = web
        web.navigationDelegate = context.coordinator
        web.allowsBackForwardNavigationGestures = true
        web.isOpaque = false
        web.backgroundColor = .systemBackground
        let refresh = UIRefreshControl()
        refresh.addTarget(context.coordinator, action: #selector(Coordinator.reload(_:)), for: .valueChanged)
        web.scrollView.refreshControl = refresh

        // Hand the device token to the web view as the cookie the computer
        // expects, then open its phone app.
        var props: [HTTPCookiePropertyKey: Any] = [
            .name: host.cookieName, .value: token, .domain: host.baseURL.host ?? "",
            .path: "/", .expires: Date().addingTimeInterval(400 * 24 * 3600),
        ]
        if host.baseURL.scheme == "https" { props[.secure] = "TRUE" }
        let url = host.baseURL
        if let cookie = HTTPCookie(properties: props) {
            config.websiteDataStore.httpCookieStore.setCookie(cookie) { web.load(URLRequest(url: url)) }
        } else {
            web.load(URLRequest(url: url))
        }
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {}

    static func dismantleUIView(_ web: WKWebView, coordinator: Coordinator) {
        web.configuration.userContentController.removeScriptMessageHandler(forName: "orbyte")
    }

    final class Coordinator: NSObject, WKNavigationDelegate, WKScriptMessageHandler {
        let parent: HostWebView
        weak var web: WKWebView?
        init(_ parent: HostWebView) { self.parent = parent }

        // Pull to refresh: reopen the computer's phone app (also after the
        // "can't reach" page).
        @objc func reload(_ sender: UIRefreshControl) {
            web?.load(URLRequest(url: parent.host.baseURL))
            sender.endRefreshing()
        }

        // Messages from the phone app (phone.js).
        func userContentController(_ uc: WKUserContentController, didReceive message: WKScriptMessage) {
            guard let body = message.body as? [String: Any] else { return }
            if body["unpaired"] as? Bool == true {
                parent.onUnpaired()
            } else if let href = body["open"] as? String, let url = URL(string: href),
                      url.scheme == "https" || url.scheme == "http" {
                UIApplication.shared.open(url)
            }
        }

        // Pages of the paired computer stay here; anything else opens in Safari.
        func webView(_ web: WKWebView, decidePolicyFor action: WKNavigationAction,
                     decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            guard let url = action.request.url else { return decisionHandler(.cancel) }
            if url.scheme == "about" { return decisionHandler(.allow) } // the offline page
            let base = parent.host.baseURL
            if url.host == base.host && url.port == base.port && url.scheme == base.scheme {
                decisionHandler(.allow)
            } else {
                if url.scheme == "https" || url.scheme == "http" { UIApplication.shared.open(url) }
                decisionHandler(.cancel)
            }
        }

        func webView(_ web: WKWebView, didFailProvisionalNavigation nav: WKNavigation!, withError error: Error) {
            let page = """
            <html><head><meta name='viewport' content='width=device-width,initial-scale=1'></head>
            <body style='font:16px -apple-system;padding:24px;color:#8590A3;background:transparent'>
            <h2 style='color:inherit'>Can't reach \(parent.host.name)</h2>
            <p>Is ORBYTE running on it, and is this iPhone on the same Tailscale network or Wi-Fi? Pull down to try again.</p>
            </body></html>
            """
            web.loadHTMLString(page, baseURL: nil)
        }
    }
}
