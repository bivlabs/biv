package settings

import "testing"

func TestSettingsShape(t *testing.T) {
	value := DefaultSettings()
	if value.OutputPath == "" || value.Title == "" || value.Retries < 0 {
		t.Fatal("invalid settings shape")
	}
}
