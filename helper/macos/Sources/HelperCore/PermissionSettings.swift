import Foundation

public enum PermissionSettings {
    public static func open(_ pane: Pane, permissions: Permissions, using opener: (URL) -> Bool) throws {
        let anchor: String
        switch pane {
        case .accessibility:
            if permissions.accessibility { return }
            anchor = "Privacy_Accessibility"
        case .screen_recording:
            if permissions.screen_recording { return }
            anchor = "Privacy_ScreenCapture"
        }
        for host in ["com.apple.settings.PrivacySecurity.extension", "com.apple.preference.security"] {
            if let url = URL(string: "x-apple.systempreferences:\(host)?\(anchor)"), opener(url) { return }
        }
        throw Failure("Biv couldn’t open the permission setting.")
    }
}
