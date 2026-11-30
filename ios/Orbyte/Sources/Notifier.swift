import BackgroundTasks
import Foundation
import UIKit
import UserNotifications

/// Local notifications for new things that need you. While the app is open
/// the Inbox shows them; in the background, iOS wakes the app now and then
/// (Background App Refresh) to check. For instant pushes, also set up ntfy
/// on the computer (README › Notifications).
enum Notifier {
    static let refreshID = "dev.orbyte.refresh"
    private static let seenKey = "orbyte.seen"

    static func requestPermission() {
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge]) { _, _ in }
    }

    /// Remembers what was waiting; notifies about anything new when the app
    /// is not in front. Safe to call from any thread.
    static func seen(_ needs: [NeedItem], host: Host, notify: Bool = false) {
        let defaults = UserDefaults.standard
        var all = defaults.dictionary(forKey: seenKey) as? [String: [String]] ?? [:]
        let before = Set(all[host.id] ?? [])
        let now = needs.map(\.stableID)
        all[host.id] = now
        defaults.set(all, forKey: seenKey)

        let total = all.values.reduce(0) { $0 + $1.count }
        DispatchQueue.main.async { UIApplication.shared.applicationIconBadgeNumber = total }

        guard notify else { return }
        for item in needs where !before.contains(item.stableID) {
            let c = UNMutableNotificationContent()
            c.title = title(for: item)
            c.body = item.text
            c.subtitle = host.name
            c.sound = .default
            c.threadIdentifier = host.id
            let req = UNNotificationRequest(identifier: host.id + "|" + item.stableID, content: c, trigger: nil)
            UNUserNotificationCenter.current().add(req)
        }
    }

    static func title(for item: NeedItem) -> String {
        let who = item.name ?? "Core"
        switch item.kind {
        case "permission": return "\(who) wants permission"
        case "question": return "\(who) needs your answer"
        case "choice": return "\(who) can't start yet"
        case "signoff": return "\(who) is done: approve its changes"
        case "plan": return "Plan for \(item.mission ?? item.plan?.key ?? "a mission") is ready"
        case "merge": return "\(who)'s PR is ready to merge"
        default: return who
        }
    }

    /// A test notification in a few seconds, so you can lock the phone or
    /// switch apps and see it arrive like a real one.
    static func sendTest(after seconds: TimeInterval = 5) {
        let c = UNMutableNotificationContent()
        c.title = "Test from Orbyte"
        c.body = "Notifications work. You'll get one like this when an agent needs you."
        c.sound = .default
        let trigger = UNTimeIntervalNotificationTrigger(timeInterval: seconds, repeats: false)
        UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: "orbyte.test", content: c, trigger: trigger))
    }

    // MARK: Background App Refresh

    static func schedule() {
        let req = BGAppRefreshTaskRequest(identifier: refreshID)
        req.earliestBeginDate = Date(timeIntervalSinceNow: 15 * 60)
        try? BGTaskScheduler.shared.submit(req)
    }

    /// Checks every paired computer once.
    static func backgroundCheck() async {
        schedule()
        for host in HostStore.saved() {
            guard let token = Keychain.get(host.id) else { continue }
            if let s = try? await API(host: host, token: token).state() {
                seen(s.needs, host: host, notify: true)
            }
        }
    }
}
