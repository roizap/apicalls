package call

import "testing"

func TestRejectModeEnv(t *testing.T) {
	cases := map[string]string{"": "lid", "lid": "lid", "PN": "pn", " pn+terminate ": "pn+terminate", "lid+terminate": "lid+terminate", "xyz": "lid"}
	for in, want := range cases {
		t.Setenv("WACALLS_REJECT_MODE", in)
		if got := rejectMode(); got != want {
			t.Errorf("rejectMode(%q) = %q, want %q", in, got, want)
		}
	}
}