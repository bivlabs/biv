import Foundation
import HelperCore
import Testing

@Test func missingPaneOnlyAndLegacyFallback() throws {
    for (pane, other, grants, anchor) in [
        (Pane.accessibility, Pane.screen_recording, Permissions(accessibility: false, screenRecording: true), "Privacy_Accessibility"),
        (.screen_recording, .accessibility, Permissions(accessibility: true, screenRecording: false), "Privacy_ScreenCapture")
    ] {
        var visited: [String] = []
        try PermissionSettings.open(other, permissions: grants) { url in visited.append(url.absoluteString); return false }
        #expect(visited.isEmpty)
        for acceptFirst in [true, false] {
            visited = []
            try PermissionSettings.open(pane, permissions: grants) { url in
                visited.append(url.absoluteString)
                return acceptFirst || visited.count == 2
            }
            let modern = "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?" + anchor
            let legacy = "x-apple.systempreferences:com.apple.preference.security?" + anchor
            #expect(visited == (acceptFirst ? [modern] : [modern, legacy]))
        }
        #expect(throws: Failure.self) { try PermissionSettings.open(pane, permissions: grants) { _ in false } }
    }
}
