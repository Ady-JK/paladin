package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/tools"
)

func diagnosticExample(severity, line, column int, text, source, code string) lspDiagnostic {
	d := lspDiagnostic{Severity: severity, Message: text, Source: source, Code: json.RawMessage(code)}
	d.Range.Start = lspPosition{Line: line, Character: column}
	return d
}

func diagnosticExamples() map[string]struct {
	input []lspDiagnostic
	want  Result
} {
	var capped []lspDiagnostic
	for i := range 25 {
		capped = append(capped,
			diagnosticExample(2, 0, 0, "warning", "", ""),
			diagnosticExample(i%2, 100-i, i%3, fmt.Sprintf("error %d", i), "", ""))
	}
	var cappedWant []tools.Diagnostic
	for i := 19; i >= 0; i-- {
		cappedWant = append(cappedWant, tools.Diagnostic{
			Line: 101 - i, Column: i%3 + 1, Message: fmt.Sprintf("error %d", i), Source: "fake",
		})
	}
	return map[string]struct {
		input []lspDiagnostic
		want  Result
	}{
		"empty": {want: Result{Server: "fake"}},
		"only non-errors": {
			input: []lspDiagnostic{
				diagnosticExample(2, 0, 0, "warning", "", ""),
				diagnosticExample(3, 0, 0, "information", "", ""),
				diagnosticExample(4, 0, 0, "hint", "", ""),
				diagnosticExample(-1, 0, 0, "unknown", "", ""),
			},
			want: Result{Server: "fake"},
		},
		"fields and stable order": {
			input: []lspDiagnostic{
				diagnosticExample(1, 2, 4, " \tfirst 🙂 \n", "engine", "123"),
				diagnosticExample(0, 0, 1, "  unspecified\nseverity  ", "", `"E0"`),
				diagnosticExample(1, 2, 4, "second\nsame location", " ", `"null"`),
				diagnosticExample(1, -2, -1, "coordinate", "", `{"id":7}`),
			},
			want: Result{Server: "fake", Errors: 4, Diagnostics: []tools.Diagnostic{
				{Line: -1, Column: 0, Message: "coordinate", Source: "fake", Code: `{"id":7}`},
				{Line: 1, Column: 2, Message: "unspecified\nseverity", Source: "fake", Code: "E0"},
				{Line: 3, Column: 5, Message: "first 🙂", Source: "engine", Code: "123"},
				{Line: 3, Column: 5, Message: "second\nsame location", Source: " "},
			}},
		},
		"rune limit": {
			input: []lspDiagnostic{
				diagnosticExample(1, 0, 0, " \n"+strings.Repeat("界🙂", 151)+"\t ", "", ""),
				diagnosticExample(1, 1, 0, strings.Repeat("界🙂", 150), "", "null"),
			},
			want: Result{Server: "fake", Errors: 2, Diagnostics: []tools.Diagnostic{
				{Line: 1, Column: 1, Message: strings.Repeat("界🙂", 150) + "…", Source: "fake"},
				{Line: 2, Column: 1, Message: strings.Repeat("界🙂", 150), Source: "fake"},
			}},
		},
		"cap before sort": {input: capped, want: Result{Server: "fake", Errors: 25, Diagnostics: cappedWant}},
	}
}

func TestDiagnosticReportContract(t *testing.T) {
	for name, tc := range diagnosticExamples() {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			got := formatDiagnostics("fake", tc.input)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
			after, err := json.Marshal(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != string(after) {
				t.Fatal("formatting changed the input diagnostics")
			}
		})
	}
}

func TestDiagnosticReportServerIdentity(t *testing.T) {
	got := formatDiagnostics("custom-language", []lspDiagnostic{diagnosticExample(1, 0, 0, "error", "", "")})
	if got.Server != "custom-language" || len(got.Diagnostics) != 1 || got.Diagnostics[0].Source != "custom-language" {
		t.Fatalf("server identity was not retained: %+v", got)
	}
}

func TestDiagnoseUsesFormattedReport(t *testing.T) {
	tc := diagnosticExamples()["fields and stable order"]
	raw, err := json.Marshal(tc.input)
	if err != nil {
		t.Fatal(err)
	}
	m, ws := fakeManager(t, "FAKE_DIAGNOSTICS="+string(raw))
	path := filepath.Join(ws, "a.fk")
	writeFile(t, path, "clean fixture document\n")
	if got := m.Diagnose(context.Background(), ws, path, nil); !reflect.DeepEqual(got, tc.want) {
		t.Fatalf("got %+v want %+v", got, tc.want)
	}
}
