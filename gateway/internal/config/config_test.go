package config

import "testing"

func TestInvalidDefaultRPM(t *testing.T) {
	for _, value := range []string{"0", "-1", "not-a-number"} {
		t.Setenv("RATE_LIMIT_DEFAULT_RPM", value)
		if _, err := Load(); err == nil {
			t.Errorf("accepted invalid RPM %q", value)
		}
	}
}
