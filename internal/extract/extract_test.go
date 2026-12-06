package extract

import (
	"testing"

	"github.com/ridloabelian/dalil-guard/internal/uri"
)

func TestExtractMultiLangRefsAndQuotes(t *testing.T) {
	input := `
Menurut QS. Al-Baqarah: 275 berbunyi: «كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ»
Dan Q 2:255 menyatakan sesuatu, sementara HR. Bukhari no. 1 menyebut "دَرْسٌ فِي قَوَاعِدِ اللُّغَةِ الْعَرَبِيَّةِ".
Lihat pula Sahih Muslim 123 dan shamela:9595:2:45 serta fatwa:mui:14-2023.
Juga سورة الإخلاص آية ١ dan صحيح مسلم رقم ٢٩٩٩.
Dan kutipan tanpa rujukan ﴿قَلَمٌ وَكِتَابٌ﴾ serta HR Departement 5 bukan hadis.
Mulailah dengan ﴿مَكْتَبَةٌ كَبِيرَةٌ﴾ (Al-Fatihah: 1).
`
	claims := Extract(input)
	if len(claims) != 10 {
		for i, c := range claims {
			t.Logf("claim[%d] = %+v", i, c)
		}
		t.Fatalf("expected 10 claims, got %d", len(claims))
	}

	want := []struct {
		kind  uri.Kind
		uri   string
		quote string
	}{
		{uri.KindQuran, "quran:2:275", "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ"},
		{uri.KindQuran, "quran:2:255", ""},
		{uri.KindHadith, "hadith:bukhari:1", "دَرْسٌ فِي قَوَاعِدِ اللُّغَةِ الْعَرَبِيَّةِ"},
		{uri.KindHadith, "hadith:muslim:123", ""},
		{uri.KindShamela, "shamela:9595:2:45", ""},
		{uri.KindFatwa, "fatwa:mui:14-2023", ""},
		{uri.KindQuran, "quran:112:1", ""},
		{uri.KindHadith, "hadith:muslim:2999", ""},
		{"", "", "قَلَمٌ وَكِتَابٌ"},
		{uri.KindQuran, "quran:1:1", "مَكْتَبَةٌ كَبِيرَةٌ"},
	}

	for i, w := range want {
		c := claims[i]
		if c.Kind != w.kind || c.ClaimedURI != w.uri || c.Quote != w.quote {
			t.Errorf("claim[%d] = (kind=%q uri=%q quote=%q), want (kind=%q uri=%q quote=%q)",
				i, c.Kind, c.ClaimedURI, c.Quote, w.kind, w.uri, w.quote)
		}
	}
}

func TestExtractEnglishHadithPairingAndOutOfRangeQuran(t *testing.T) {
	input := `Sahih Muslim 2564: "A general handbook sentence for testing extraction." And fake quran:115:1.`
	claims := Extract(input)
	if len(claims) != 2 {
		t.Fatalf("expected 2 claims, got %d: %+v", len(claims), claims)
	}
	if claims[0].ClaimedURI != "hadith:muslim:2564" || claims[0].Quote != "A general handbook sentence for testing extraction." {
		t.Errorf("unexpected claim[0]: %+v", claims[0])
	}
	if claims[1].ClaimedURI != "quran:115:1" || claims[1].Surah != 115 || claims[1].Ayah != 1 {
		t.Errorf("unexpected claim[1]: %+v", claims[1])
	}
}

func TestExtractQuranRangesAndExpandedHadith(t *testing.T) {
	input := `
Baca QS. Al-Ikhlas: 1-4 dan Q 94:5-6 serta quran:112:1-4 dan (Al-Ikhlas: 1-4) dan سورة الإخلاص الآيات ١-٤.
Hadis HR. Bukhari, no. 1 dan HR. Al-Bukhari (6018) serta HR. Abu Dawud no. 10.
Lalu سنن ابي داود رقم ١ dan رواه الترمذي رقم ١٩٨٧ dan مسند أحمد رقم ١ dan موطأ مالك رقم ١.
Juga Sunan ad-Darimi 12 dan Arbain Nawawi 1, sementara HR Departement 5 tetap diabaikan.
`
	claims := Extract(input)
	wantURIs := []string{
		"quran:112:1-4",
		"quran:94:5-6",
		"quran:112:1-4",
		"quran:112:1-4",
		"quran:112:1-4",
		"hadith:bukhari:1",
		"hadith:bukhari:6018",
		"hadith:abudawud:10",
		"hadith:abudawud:1",
		"hadith:tirmidhi:1987",
		"hadith:ahmad:1",
		"hadith:malik:1",
		"hadith:darimi:12",
		"hadith:nawawi:1",
	}
	if len(claims) != len(wantURIs) {
		for i, c := range claims {
			t.Logf("claim[%d] = %+v", i, c)
		}
		t.Fatalf("expected %d claims, got %d", len(wantURIs), len(claims))
	}
	for i, w := range wantURIs {
		if claims[i].ClaimedURI != w {
			t.Errorf("claim[%d].ClaimedURI = %q, want %q (raw=%q)", i, claims[i].ClaimedURI, w, claims[i].RawText)
		}
	}
}
