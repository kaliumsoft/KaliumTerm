package native

import "testing"

func TestFindTerminalText(t *testing.T) {
	const buffer = "first\nError [42]\nerror [43] error\nlast"
	for _, tt := range []struct {
		name, query, want, status string
		regex                     bool
	}{
		{"literal", "ERROR", "Error [42]\nerror [43] error", "3 matches.", false},
		{"literal metacharacters", "[42]", "Error [42]", "1 match.", false},
		{"regex", "error \\[4[0-9]\\]", "error [43] error", "1 match.", true},
		{"multiline", "42\\]\\nerror", "Error [42]\nerror [43] error", "1 match.", true},
		{"absent", "missing", "", "No matches.", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, status := findTerminalText(buffer, tt.query, tt.regex)
			if got != tt.want || status != tt.status {
				t.Fatalf("got %q (%s), want %q (%s)", got, status, tt.want, tt.status)
			}
		})
	}
}
