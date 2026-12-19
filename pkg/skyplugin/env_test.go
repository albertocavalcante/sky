package skyplugin

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNoColor(t *testing.T) {
	tests := []struct {
		name     string
		skyNoCol *string
		noCol    *string
		want     bool
	}{
		{name: "both unset", want: false},
		{name: "NO_COLOR empty string per no-color.org", noCol: strPtr(""), want: false},
		{name: "NO_COLOR non-empty", noCol: strPtr("1"), want: true},
		{name: "NO_COLOR arbitrary non-empty", noCol: strPtr("yes"), want: true},
		{name: "SKY_NO_COLOR=1", skyNoCol: strPtr("1"), want: true},
		{name: "SKY_NO_COLOR=0", skyNoCol: strPtr("0"), want: false},
		{name: "SKY_NO_COLOR=0 with NO_COLOR empty", skyNoCol: strPtr("0"), noCol: strPtr(""), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvNoColor, "")
			t.Setenv("NO_COLOR", "")
			_ = os.Unsetenv(EnvNoColor)
			_ = os.Unsetenv("NO_COLOR")
			if tc.skyNoCol != nil {
				t.Setenv(EnvNoColor, *tc.skyNoCol)
			}
			if tc.noCol != nil {
				t.Setenv("NO_COLOR", *tc.noCol)
			}

			if got := NoColor(); got != tc.want {
				t.Fatalf("NoColor() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConfigDir_MatchesUserConfigDir(t *testing.T) {
	t.Setenv(EnvConfigDir, "")
	_ = os.Unsetenv(EnvConfigDir)

	base, err := os.UserConfigDir()
	if err != nil {
		t.Skipf("os.UserConfigDir unavailable: %v", err)
	}
	want := filepath.Join(base, "sky")
	if got := ConfigDir(); got != want {
		t.Fatalf("ConfigDir() = %q, want %q", got, want)
	}
}

func TestConfigDir_EnvOverride(t *testing.T) {
	t.Setenv(EnvConfigDir, "/custom/sky")
	if got := ConfigDir(); got != "/custom/sky" {
		t.Fatalf("ConfigDir() = %q, want /custom/sky", got)
	}
}

func strPtr(s string) *string { return &s }
