package uri

import "testing"

func TestParseValidURIs(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"quran:2:275", "quran:2:275"},
		{"quran:١١٢:١", "quran:112:1"},
		{"quran:112:1-4", "quran:112:1-4"},
		{"quran:١١٢:١-٤", "quran:112:1-4"},
		{"quran:94:5–6", "quran:94:5-6"},
		{"hadith:bukhari:1", "hadith:bukhari:1"},
		{"hadith:Sahih al-Bukhari:402.2", "hadith:bukhari:402.2"},
		{"hadith:صحيح مسلم:2999", "hadith:muslim:2999"},
		{"shamela:9595:2:45", "shamela:9595:2:45"},
		{"fatwa:mui:14-2023", "fatwa:mui:14-2023"},
	}
	for _, tc := range cases {
		got, err := Parse(tc.in)
		if err != nil {
			t.Fatalf("Parse(%q) unexpected error: %v", tc.in, err)
		}
		if got.String() != tc.want {
			t.Errorf("Parse(%q).String() = %q, want %q", tc.in, got.String(), tc.want)
		}
	}
}

func TestParseInvalidURIs(t *testing.T) {
	invalid := []string{
		"",
		"quran:0:1",
		"quran:115:1",
		"quran:2:0",
		"quran:2",
		"quran:112:4-1",
		"quran:112:2-2",
		"quran:112:1-",
		"hadith:bukhari:0",
		"hadith:bukhari:abc",
		"shamela:10:0:1",
		"shamela:10:1",
		"fatwa:mui",
		"unknown:1:2",
	}
	for _, raw := range invalid {
		if got, err := Parse(raw); err == nil {
			t.Errorf("Parse(%q) expected error, got %+v", raw, got)
		}
	}
}

func TestParseShamelaPage(t *testing.T) {
	cases := []struct {
		raw      string
		wantVol  int
		wantPage int
		wantOK   bool
	}{
		{"V02P045", 2, 45, true},
		{"v1p9", 1, 9, true},
		{"P012", 1, 12, true},
		{"3:120", 3, 120, true},
		{"42", 1, 42, true},
		{"2:255", 2, 255, true},
		{"V00P001", 0, 0, false},
		{"bad", 0, 0, false},
	}
	for _, tc := range cases {
		v, p, ok := ParseShamelaPage(tc.raw)
		if ok != tc.wantOK || v != tc.wantVol || p != tc.wantPage {
			t.Errorf("ParseShamelaPage(%q) = (%d, %d, %v), want (%d, %d, %v)",
				tc.raw, v, p, ok, tc.wantVol, tc.wantPage, tc.wantOK)
		}
	}
}
