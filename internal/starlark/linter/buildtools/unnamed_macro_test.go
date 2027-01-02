package buildtools

import "testing"

func TestReplaceMacroReason(t *testing.T) {
	tests := []struct {
		name   string
		msg    string
		reason string
		want   string
	}{
		{
			name:   "replaces standard upstream phrase",
			msg:    `The macro "my_macro" should have a keyword argument called "name". It is considered a macro because it calls another macro "some rule" on line 1.`,
			reason: `another macro "helper" on line 12.`,
			want:   `The macro "my_macro" should have a keyword argument called "name". It is considered a macro because it calls another macro "helper" on line 12.`,
		},
		{
			name:   "leaves message unchanged when line digits are missing",
			msg:    `calls another macro "some rule" on line x.`,
			reason: `replacement`,
			want:   `calls another macro "some rule" on line x.`,
		},
		{
			name:   "leaves message unchanged when trailing period is missing",
			msg:    `calls another macro "some rule" on line 42`,
			reason: `replacement`,
			want:   `calls another macro "some rule" on line 42`,
		},
		{
			name:   "replaces multiple occurrences",
			msg:    `a another macro "x" on line 1. and another macro "y" on line 20. end`,
			reason: `R`,
			want:   `a R and R end`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := replaceMacroReason(tc.msg, tc.reason); got != tc.want {
				t.Errorf("replaceMacroReason() = %q, want %q", got, tc.want)
			}
		})
	}
}
