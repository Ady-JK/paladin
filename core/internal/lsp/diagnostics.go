package lsp

import (
	"sort"
	"strings"

	"github.com/Ady-JK/paladin/core/internal/tools"
)

const (
	maxReport       = 20
	maxMessageRunes = 300
)

func formatDiagnostics(serverID string, diags []lspDiagnostic) Result {
	res := Result{Server: serverID}
	for _, d := range diags {
		if d.Severity != SeverityError && d.Severity != 0 {
			continue
		}
		res.Errors++
		if len(res.Diagnostics) == maxReport {
			continue
		}
		msg := strings.TrimSpace(d.Message)
		if r := []rune(msg); len(r) > maxMessageRunes {
			msg = string(r[:maxMessageRunes]) + "…"
		}
		res.Diagnostics = append(res.Diagnostics, tools.Diagnostic{
			Line: d.Range.Start.Line + 1, Column: d.Range.Start.Character + 1,
			Message: msg, Source: firstNonEmpty(d.Source, serverID), Code: codeText(d.Code),
		})
	}
	sort.SliceStable(res.Diagnostics, func(i, j int) bool {
		a, b := res.Diagnostics[i], res.Diagnostics[j]
		return a.Line < b.Line || (a.Line == b.Line && a.Column < b.Column)
	})
	return res
}

func codeText(raw []byte) string {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "null" {
		return ""
	}
	return s
}
