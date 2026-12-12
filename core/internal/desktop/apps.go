package desktop

import "strings"

func NeverControl(id string, hosts []App) bool {
	switch strings.ToLower(id) {
	case "", "com.apple.systempreferences", "com.apple.keychainaccess",
		"com.apple.passwords", "com.apple.activitymonitor", "com.apple.scripteditor2",
		"com.apple.automator", "com.apple.shortcuts", "com.apple.terminal":
		return true
	}
	for _, host := range hosts {
		if strings.EqualFold(host.BundleID, id) {
			return true
		}
	}
	return false
}
