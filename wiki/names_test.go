package wiki

import "testing"

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"Acme":               "acme",
		"  ACME   Corp.  ":   "acme corp",
		"acme-corp":          "acme corp",
		"Acme, Inc. (Texas)": "acme inc texas",
		"AT&T":               "at t",
		"Société Générale":   "société générale",
		"3M":                 "3m",
		"?!":                 "",
		"":                   "",
	}
	for name, want := range cases {
		if got := NormalizeName(name); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", name, got, want)
		}
	}
}
