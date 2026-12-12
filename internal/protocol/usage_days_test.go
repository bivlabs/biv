package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestUsageReportChecksItsDaysAndPlanShares(t *testing.T) {
	base := `{"observed_at":"2026-12-03T01:00:00Z","scope":"retained-core-journals","billing":"unmeasured","quota":"unmeasured","sources":[],"groups":[]`
	valid := base + `,"zone":"KST+09:00","days":[{"day":"2026-12-03","turns":2,"measured":1,` +
		`"plan":[{"provider":"openai","window":"seven_day","estimated_used_percent":2.5,"turns":1}],` +
		`"tokens":{"output":{"value":3,"reported":1,"unreported":1}},"background":{}}],` +
		`"plan":[{"provider":"openai","window":"seven_day","estimated_used_percent":4,"turns":2}]}`
	var report UsageReport
	if err := json.Unmarshal([]byte(valid), &report); err != nil || report.Zone != "KST+09:00" || len(report.Days) != 1 ||
		report.Days[0].Measured != 1 || len(report.Plan) != 1 || report.Plan[0].Turns != 2 {
		t.Fatalf("report: %+v %v", report, err)
	}
	if err := json.Unmarshal([]byte(base+"}"), &report); err != nil || report.Days != nil {
		t.Fatalf("an engine without days must still decode: %+v %v", report, err)
	}
	for name, bad := range map[string]string{
		"measured above turns":   strings.Replace(valid, `"measured":1`, `"measured":3`, 1),
		"reported without value": strings.Replace(valid, `"value":3,`, `"value":null,`, 1),
		"negative day share":     strings.Replace(valid, `"estimated_used_percent":2.5`, `"estimated_used_percent":-1`, 1),
		"total share no turns":   strings.Replace(valid, `"estimated_used_percent":4,"turns":2`, `"estimated_used_percent":4,"turns":0`, 1),
		"not a day":              strings.Replace(valid, `"day":"2026-12-03"`, `"day":"tomorrow"`, 1),
	} {
		if err := json.Unmarshal([]byte(bad), &report); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
