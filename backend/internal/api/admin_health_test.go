package api

import (
	"testing"
	"ziyuan-backend/internal/model"
)

func TestSourceDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		enabled, checked, online int
		status                   DiagnosticStatus
		overall                  string
	}{
		{"disabled", 0, 0, 0, DiagWarn, "warning"},
		{"not checked", 3, 0, 0, DiagWarn, "warning"},
		{"partly checked", 3, 1, 0, DiagWarn, "warning"},
		{"all offline", 3, 3, 0, DiagFail, "critical"},
		{"online", 3, 3, 1, DiagPass, "healthy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item, penalty := diagnoseSources(model.SourceStats{TotalSources: 3, EnabledSources: tc.enabled, CheckedSources: tc.checked, OnlineSources: tc.online})
			status, _ := diagnosticSummary([]DiagnosticItem{{Status: DiagPass}, item}, 100-penalty)
			if item.Status != tc.status || status != tc.overall {
				t.Fatalf("%+v, overall %s", item, status)
			}
		})
	}
}
