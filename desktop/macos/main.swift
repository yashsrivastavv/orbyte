// Orbyte for macOS: a native window around the mission board that the
// Orbyte daemon serves on 127.0.0.1. It starts the daemon if it is not running.
import Cocoa
import WebKit
import UniformTypeIdentifiers

let boardURL = URL(string: ProcessInfo.processInfo.environment["ORBYTE_URL"] ?? "http://127.0.0.1:7733/")!

// The strip under the title bar: the page fills the whole window, so this
// is what you drag the window by (and double-click to zoom).
final class TitleBarStrip: NSView {
    // Drag the window ourselves: relying on mouseDownCanMoveWindow stopped
    // working once the window had been resized, because the web view under
    // the strip can take the event first.
    override func mouseDown(with event: NSEvent) {
        if event.clickCount == 2 {
            window?.performZoom(nil)
        } else {
            window?.performDrag(with: event)
        }
    }
    // The strip is invisible but must still be hit before the web view.
    override func hitTest(_ point: NSPoint) -> NSView? {
        return frame.contains(point) ? self : nil
    }
    override var acceptsFirstResponder: Bool { false }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
}

final class AppDelegate: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
    var window: NSWindow!
    var webView: WKWebView!

    func applicationDidFinishLaunching(_ notification: Notification) {
        buildMenu()
        // The page tells the app its theme through this handler; its presence
        // also tells the page it runs in the desktop app (translucent look).
        let config = WKWebViewConfiguration()
        config.userContentController.add(self, name: "orbyte")
        webView = WKWebView(frame: .zero, configuration: config)
        webView.navigationDelegate = self
        webView.uiDelegate = self
        // A transparent page background lets the window's vibrancy show
        // through where the page leaves it see-through (the sidebar).
        if webView.responds(to: NSSelectorFromString("setDrawsBackground:")) {
            webView.setValue(false, forKey: "drawsBackground")
        }
        if #available(macOS 12.0, *) { webView.underPageBackgroundColor = .clear }

        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1440, height: 900),
                          styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                          backing: .buffered, defer: false)
        window.title = "Orbyte"
        window.titleVisibility = .hidden
        window.titlebarAppearsTransparent = true
        window.minSize = NSSize(width: 960, height: 600)

        // Translucent window: macOS's sidebar material behind the page. It
        // turns solid by itself when Reduce transparency is on.
        let glass = NSVisualEffectView()
        glass.material = .sidebar
        glass.blendingMode = .behindWindow
        glass.state = .followsWindowActiveState
        window.contentView = glass
        webView.frame = glass.bounds
        webView.autoresizingMask = [.width, .height]
        glass.addSubview(webView)
        // Pinned to the top with constraints, so it follows every resize,
        // and kept above the web view.
        let strip = TitleBarStrip()
        strip.translatesAutoresizingMaskIntoConstraints = false
        glass.addSubview(strip, positioned: .above, relativeTo: webView)
        NSLayoutConstraint.activate([
            strip.topAnchor.constraint(equalTo: glass.topAnchor),
            strip.leadingAnchor.constraint(equalTo: glass.leadingAnchor),
            strip.trailingAnchor.constraint(equalTo: glass.trailingAnchor),
            strip.heightAnchor.constraint(equalToConstant: 30),
        ])

        window.center()
        window.setFrameAutosaveName("Orbyte.main")
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)

        showMessage("Connecting to the Orbyte daemon…")
        connect(attempt: 0)
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }

    // MARK: daemon

    func connect(attempt: Int) {
        checkHealth { ok in
            if ok {
                self.checkBoard()
                return
            }
            if attempt == 0 { self.startDaemon() }
            if attempt >= 40 {
                self.showMessage("The Orbyte daemon did not start.\n\nOpen Terminal and run: orbyte start\nIts log is in ~/.orbyte/app-daemon.log. Then press ⌘R.")
                return
            }
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { self.connect(attempt: attempt + 1) }
        }
    }

    // An older daemon answers /api/v1/health but has no board page: say so
    // instead of showing a bare 404.
    func checkBoard() {
        var req = URLRequest(url: boardURL)
        req.timeoutInterval = 2
        URLSession.shared.dataTask(with: req) { _, response, _ in
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            DispatchQueue.main.async {
                if code == 404 {
                    self.showMessage("An older Orbyte daemon is running, without the board.\n\nRestart it: in Terminal run  orbyte stop  (or press Control-c where it runs),\nthen press ⌘R here and Orbyte starts the new one.")
                } else {
                    self.webView.load(URLRequest(url: boardURL))
                }
            }
        }.resume()
    }

    func checkHealth(_ done: @escaping (Bool) -> Void) {
        var req = URLRequest(url: boardURL.appendingPathComponent("api/v1/health"))
        req.timeoutInterval = 1
        URLSession.shared.dataTask(with: req) { _, response, _ in
            let ok = (response as? HTTPURLResponse)?.statusCode == 200
            DispatchQueue.main.async { done(ok) }
        }.resume()
    }

    // A login shell loads ~/.zshrc, so the daemon gets the same PATH and
    // ORBYTE_* / token settings as in Terminal. The daemon keeps running after
    // the window closes, and so do the agents.
    func startDaemon() {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/bin/zsh")
        // The app from the DMG carries its own orbyte; a hand-built app uses
        // the one on the user's PATH.
        let bin = bundledOrbyte().map { "'" + $0.replacingOccurrences(of: "'", with: "'\\''") + "'" } ?? "orbyte"
        p.arguments = ["-lic", "mkdir -p \"$HOME/.orbyte\" && exec \(bin) start >> \"$HOME/.orbyte/app-daemon.log\" 2>&1"]
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        do { try p.run() } catch {
            showMessage("Could not run orbyte: \(error.localizedDescription)")
        }
    }

    func bundledOrbyte() -> String? {
        guard let path = Bundle.main.resourceURL?.appendingPathComponent("bin/orbyte").path,
              FileManager.default.isExecutableFile(atPath: path) else { return nil }
        return path
    }

    // Puts the app's orbyte in /usr/local/bin, so Terminal (and Claude Code
    // outside Orbyte) can run it. macOS asks for an administrator password.
    @objc func installCommandLineTool(_ sender: Any?) {
        guard let bin = bundledOrbyte() else {
            alert("This copy of Orbyte has no command-line tool inside.", "Install orbyte from the README, or download Orbyte from getorbyte.dev.")
            return
        }
        let q = { (s: String) in "'" + s.replacingOccurrences(of: "'", with: "'\\''") + "'" }
        let shell = "mkdir -p /usr/local/bin && ln -sf \(q(bin)) /usr/local/bin/orbyte"
        let script = "do shell script \"" + shell.replacingOccurrences(of: "\\", with: "\\\\").replacingOccurrences(of: "\"", with: "\\\"") + "\" with administrator privileges"
        var error: NSDictionary?
        NSAppleScript(source: script)?.executeAndReturnError(&error)
        if let error = error, (error[NSAppleScript.errorNumber] as? Int) != -128 {
            alert("Could not install the command-line tool.", (error[NSAppleScript.errorMessage] as? String) ?? "")
        } else if error == nil {
            alert("orbyte is installed.", "Open a new Terminal window and run: orbyte ls")
        }
    }

    func alert(_ title: String, _ text: String) {
        let a = NSAlert()
        a.messageText = title
        a.informativeText = text
        a.runModal()
    }

    func showMessage(_ text: String) {
        let escaped = text
            .replacingOccurrences(of: "&", with: "&amp;")
            .replacingOccurrences(of: "<", with: "&lt;")
            .replacingOccurrences(of: ">", with: "&gt;")
        let html = """
        <html><body style="margin:0;height:100vh;display:flex;align-items:center;justify-content:center;
        background:transparent;color:#8590A3;font:15px -apple-system,sans-serif;white-space:pre-wrap;text-align:center">
        <div>\(escaped)</div></body></html>
        """
        webView.loadHTMLString(html, baseURL: nil)
    }

    @objc func reload(_ sender: Any?) { connect(attempt: 1) }

    // The page's Light / Dark switch sets the window's appearance too, so the
    // translucent material matches it.
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard message.name == "orbyte", let body = message.body as? [String: Any] else { return }
        if let theme = body["theme"] as? String {
            window.appearance = NSAppearance(named: theme == "light" ? .aqua : .darkAqua)
        }
        // Settings asked the daemon to stop so saved changes apply: start it
        // again and reload once it answers.
        if body["restart"] as? Bool == true {
            showMessage("Restarting Orbyte…")
            DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { self.connect(attempt: 0) }
        }
    }

    // MARK: links: the board stays in the window, everything else opens in the browser

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if let url = action.request.url, action.navigationType == .linkActivated,
           url.host != boardURL.host || url.port != boardURL.port {
            NSWorkspace.shared.open(url)
            decisionHandler(.cancel)
            return
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = action.request.url { NSWorkspace.shared.open(url) }
        return nil
    }

    // A page's file field (Attach a picture) opens the Mac's own file
    // picker. Without this, WKWebView shows nothing when it is clicked.
    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.message = "Choose pictures to send to the agent"
        panel.allowedContentTypes = [.png, .jpeg, .gif, .webP]
        if let window = webView.window {
            panel.beginSheetModal(for: window) { r in completionHandler(r == .OK ? panel.urls : nil) }
        } else {
            completionHandler(panel.runModal() == .OK ? panel.urls : nil)
        }
    }

    // MARK: menus (the Edit menu is what makes copy and paste work in text fields)

    func buildMenu() {
        let main = NSMenu()

        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "About Orbyte", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        let cli = NSMenuItem(title: "Install Command Line Tool…", action: #selector(installCommandLineTool(_:)), keyEquivalent: "")
        cli.target = self
        appMenu.addItem(cli)
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "Hide Orbyte", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        appMenu.addItem(withTitle: "Quit Orbyte", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appItem.submenu = appMenu
        main.addItem(appItem)

        let editItem = NSMenuItem()
        let edit = NSMenu(title: "Edit")
        edit.addItem(withTitle: "Undo", action: Selector(("undo:")), keyEquivalent: "z")
        edit.addItem(withTitle: "Redo", action: Selector(("redo:")), keyEquivalent: "Z")
        edit.addItem(.separator())
        edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editItem.submenu = edit
        main.addItem(editItem)

        let viewItem = NSMenuItem()
        let view = NSMenu(title: "View")
        let reloadItem = NSMenuItem(title: "Reload", action: #selector(reload(_:)), keyEquivalent: "r")
        reloadItem.target = self
        view.addItem(reloadItem)
        viewItem.submenu = view
        main.addItem(viewItem)

        let windowItem = NSMenuItem()
        let windowMenu = NSMenu(title: "Window")
        windowMenu.addItem(withTitle: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        windowMenu.addItem(withTitle: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        windowItem.submenu = windowMenu
        main.addItem(windowItem)
        NSApp.windowsMenu = windowMenu

        NSApp.mainMenu = main
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()
