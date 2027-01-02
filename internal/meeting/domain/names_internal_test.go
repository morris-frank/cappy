package domain

import "testing"

func TestPhoneticKeys(t *testing.T) {
	for _, tc := range []struct{ word, cologne, metaphone string }{
		{"Müller-Lüdenscheidt", "65752682", ""},
		{"Wikipedia", "3412", ""},
		{"Breschnew", "17863", ""},
		{"knight", "", "NT"},
		{"Phillips", "", "FLPS"},
	} {
		if got := cologne(foldName(tc.word)); tc.cologne != "" && got != tc.cologne {
			t.Errorf("cologne(%q) = %q, want %q", tc.word, got, tc.cologne)
		}
		if got := metaphone(foldName(tc.word)); tc.metaphone != "" && got != tc.metaphone {
			t.Errorf("metaphone(%q) = %q, want %q", tc.word, got, tc.metaphone)
		}
	}
}
