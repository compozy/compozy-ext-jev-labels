package main

import "testing"

func TestIsJSONRPC(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n", true},
		{`{"session_id":"sess-1","session_type":"user","turn_id":"t-1"}`, false},
		{"", false},
	}
	for _, tt := range tests {
		if got := isJSONRPC([]byte(tt.line)); got != tt.want {
			t.Fatalf("isJSONRPC(%q) = %v, want %v", tt.line, got, tt.want)
		}
	}
}
