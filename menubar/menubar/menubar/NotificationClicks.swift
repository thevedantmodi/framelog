import AppKit
import UserNotifications

// Opens the file a notification points at (a card receipt) when the user
// clicks it. Installed once as the notification center's delegate.
final class NotificationClicks: NSObject, UNUserNotificationCenterDelegate {
    static let shared = NotificationClicks()
    static let openPathKey = "openPath"

    func install() {
        UNUserNotificationCenter.current().delegate = self
    }

    // Keep showing banners even when the menu is open (the app counts as
    // frontmost then, and without this macOS would swallow them).
    func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        completionHandler([.banner, .list])
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping () -> Void
    ) {
        if response.actionIdentifier == UNNotificationDefaultActionIdentifier,
            let path = notificationOpenPath(response.notification.request.content.userInfo)
        {
            DispatchQueue.main.async { NSWorkspace.shared.open(URL(fileURLWithPath: path)) }
        }
        completionHandler()
    }
}

// The file a notification should open, if it names one that still exists.
func notificationOpenPath(
    _ userInfo: [AnyHashable: Any], fileExists: (String) -> Bool = { FileManager.default.fileExists(atPath: $0) }
) -> String? {
    guard let path = userInfo[NotificationClicks.openPathKey] as? String, !path.isEmpty,
        fileExists(path)
    else { return nil }
    return path
}
