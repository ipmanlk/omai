package jsonutil

import (
	"strings"
	"testing"
)

func TestDecodeStrict(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}
	tests := []struct {
		name    string
		data    string
		wantErr string
	}{
		{name: "single value", data: `{"name":"editor"}`},
		{name: "trailing whitespace", data: "{\"name\":\"editor\"}\n\t "},
		{name: "unknown field", data: `{"name":"editor","extra":1}`, wantErr: "unknown field"},
		{name: "trailing value", data: `{"name":"editor"} {"name":"other"}`, wantErr: "multiple JSON values"},
		{name: "malformed", data: `{`, wantErr: "unexpected EOF"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var got payload
			err := DecodeStrict([]byte(test.data), &got, "test file")
			if test.wantErr != "" {
				if err == nil {
					t.Fatalf("DecodeStrict() error = nil, want error containing %q", test.wantErr)
				}
				if !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("DecodeStrict() error = %q, want %q", err, test.wantErr)
				}
				if !strings.Contains(err.Error(), "test file") {
					t.Errorf("DecodeStrict() error = %q, want the label", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeStrict() error = %v", err)
			}
			if got.Name != "editor" {
				t.Errorf("decoded name = %q, want editor", got.Name)
			}
		})
	}
}
