package corpus

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestJSONLFatwaBackendFileAndDir(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	file1 := filepath.Join(dir, "dsn-mui.jsonl")
	line1 := `{"canonical_uri":"fatwa:dsn-mui:004-2000","authority":"dsn-mui","official_number":"04/DSN-MUI/IV/2000","year":2000,"title_id":"Murabahah","title_en":"Murabahah (Cost-Plus Sale Financing)","title_ar":"المرابحة","domain":"perbankan_syariah","ruling_position":"permitted_with_conditions","ruling_summary":"Lembaga keuangan syariah dapat membiayai pengadaan barang melalui akad jual beli murabahah.","official_source_url":"https://dsnmui.or.id/kategori/fatwa/","verification_status":"verified_official"}`
	if err := os.WriteFile(file1, []byte(line1+"\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	file2 := filepath.Join(dir, "aaoifi.jsonl")
	line2 := `{"canonical_uri":"fatwa:aaoifi:ss-2","authority":"aaoifi","official_number":"Shari'ah Standard No. 2","year":2000,"title_id":"Kartu Debit dan Kredit","title_en":"Debit Card and Credit Card","title_ar":"بطاقة الحسم","domain":"muamalah_fintech","ruling_position":"distinguished","ruling_summary":"Penerbitan debit card dan charge card dibolehkan selama tanpa bunga.","official_source_url":"https://aaoifi.com","verification_status":"verified_official"}`
	if err := os.WriteFile(file2, []byte(line2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Open single file
	single, err := OpenJSONLFatwa(file1)
	if err != nil {
		t.Fatalf("OpenJSONLFatwa file: %v", err)
	}
	defer single.Close()
	if single.Count() != 1 || single.Name() != "jsonl:fiqh-muashir" {
		t.Fatalf("unexpected single count/name: %d %s", single.Count(), single.Name())
	}

	// 2. Open directory
	fb, err := OpenJSONLFatwa(dir)
	if err != nil {
		t.Fatalf("OpenJSONLFatwa dir: %v", err)
	}
	defer fb.Close()
	if fb.Count() != 2 {
		t.Fatalf("expected 2 fatwas from dir, got %d", fb.Count())
	}

	rec, err := fb.Lookup(ctx, "DSN-MUI", "004-2000")
	if err != nil || rec == nil || rec.URI != "fatwa:dsn-mui:004-2000" || rec.TitleAR != "المرابحة" {
		t.Fatalf("Lookup failed: rec=%+v err=%v", rec, err)
	}

	miss, err := fb.Lookup(ctx, "mui", "999-2099")
	if err != nil || miss != nil {
		t.Fatalf("expected nil on missing fatwa, got %+v err=%v", miss, err)
	}

	// Latin search
	resLat, err := fb.Search(ctx, "pengadaan barang melalui akad jual beli murabahah", 5)
	if err != nil || len(resLat) == 0 || resLat[0].URI != "fatwa:dsn-mui:004-2000" {
		t.Fatalf("Latin Search failed: res=%+v err=%v", resLat, err)
	}

	// Arabic search
	resAr, err := fb.Search(ctx, "بطاقة الحسم", 5)
	if err != nil || len(resAr) == 0 || resAr[0].URI != "fatwa:aaoifi:ss-2" {
		t.Fatalf("Arabic Search failed: res=%+v err=%v", resAr, err)
	}
}
