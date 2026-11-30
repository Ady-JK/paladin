package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestIDEContentRPCRequiresExplicitText(t *testing.T) {
	for _, method := range []struct{ name, message string }{
		{"ideDiagnose", "editor diagnostics require content"},
		{"ideSaveFile", "IDE save requires text content"},
	} {
		for _, raw := range []string{"", "null", "{}", "{\"content\":null}"} {
			t.Run(method.name+"/"+raw, func(t *testing.T) {
				result, err := methods[method.name].handle(nil, parseArgs(json.RawMessage(raw)))
				if result != nil || err == nil || err.Error() != method.message {
					t.Fatalf("missing text = %v, %v; want %q before runtime access", result, err, method.message)
				}
			})
		}
	}
}

func TestIDETypedRPCDecodesBeforeRuntimeAccess(t *testing.T) {
	for _, method := range []string{"ideDiagnose", "ideSaveFile", "ideLayoutSet", "ideFileStatuses"} {
		for _, tc := range []struct {
			name, raw string
			syntax    bool
		}{
			{"syntax", "{", true},
			{"array", "[]", false},
			{"cwd type", "{\"cwd\":false}", false},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				result, err := methods[method].handle(nil, parseArgs(json.RawMessage(tc.raw)))
				if result != nil || err == nil || !strings.HasPrefix(err.Error(), "invalid params: ") {
					t.Fatalf("invalid params reached the runtime: %v, %v", result, err)
				}
				var syntax *json.SyntaxError
				var wrongType *json.UnmarshalTypeError
				if tc.syntax && !errors.As(err, &syntax) || !tc.syntax && !errors.As(err, &wrongType) {
					t.Fatalf("JSON decoding error lost its cause: %T, %v", err, err)
				}
			})
		}
	}
}
