package contact

import (
	"strings"
	"testing"
)

func TestExistingForm(t *testing.T) {
	if html := RenderContactForm("ready"); !strings.Contains(html, "<form") || !strings.Contains(html, "ready") {
		t.Fatal("contact form or status missing")
	}
}
