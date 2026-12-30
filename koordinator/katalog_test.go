package koordinator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func katalogAc(t *testing.T, klasor string) *ShardYerlesim {
	t.Helper()
	y, err := YeniShardYerlesim(nil, 2, klasor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { y.dosya.Close() })
	return y
}

func katalogDoldur(t *testing.T, klasor string) {
	t.Helper()
	y := katalogAc(t, klasor)
	for id := uint64(1); id <= 3; id++ {
		if err := y.katalogaYaz(id, []uint32{uint32(id), uint32(id + 1)}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKatalogYenidenYuklenir(t *testing.T) {
	klasor := t.TempDir()
	katalogDoldur(t, klasor)
	y := katalogAc(t, klasor)
	if d := y.katalog[2]; y.Toplam() != 3 || len(d) != 2 || d[0] != 2 || d[1] != 3 {
		t.Fatalf("katalog yanlış yüklendi: %v", y.katalog)
	}
	// Yeniden başlatmadan sonra da kayıtlı id reddedilmelidir.
	if err := y.Ekle(context.Background(), 2, "x", nil); !errors.Is(err, ErrVar) {
		t.Fatalf("ErrVar bekleniyordu: %v", err)
	}
}

// Son satır, her olası uzunlukta yarım kalmış olabilir.
func TestKatalogYarimSatirKesilir(t *testing.T) {
	satir := satirYap(4, []uint32{4, 5})
	for n := 1; n < len(satir); n++ {
		klasor := t.TempDir()
		katalogDoldur(t, klasor)
		yol := filepath.Join(klasor, katalogAd)
		b, _ := os.ReadFile(yol)
		if err := os.WriteFile(yol, append(b, satir[:n]...), 0o644); err != nil {
			t.Fatal(err)
		}
		y := katalogAc(t, klasor)
		if y.Toplam() != 3 {
			t.Fatalf("n=%d: %d kayıt", n, y.Toplam())
		}
		// Kesilen yerin arkasına düzgün yazılabilmelidir.
		if err := y.katalogaYaz(4, []uint32{4, 5}); err != nil {
			t.Fatal(err)
		}
		if y := katalogAc(t, klasor); y.Toplam() != 4 {
			t.Fatalf("n=%d: onarımdan sonra %d kayıt", n, y.Toplam())
		}
	}
}

// Ortadaki bozukluk sessizce kesilmemelidir: sonraki OK'li kayıtlar silinirdi.
func TestKatalogOrtadakiBozuklukHata(t *testing.T) {
	klasor := t.TempDir()
	katalogDoldur(t, klasor)
	yol := filepath.Join(klasor, katalogAd)
	b, _ := os.ReadFile(yol)
	b[2] = '9'
	if err := os.WriteFile(yol, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := YeniShardYerlesim(nil, 2, klasor); err == nil {
		t.Fatal("bozuk katalog hatasız açıldı")
	}
}

func TestEklenmekteOlanIdReddedilir(t *testing.T) {
	y := katalogAc(t, t.TempDir())
	y.bekleyen[7] = true
	if err := y.Ekle(context.Background(), 7, "x", nil); !errors.Is(err, ErrVar) {
		t.Fatalf("ErrVar bekleniyordu: %v", err)
	}
}
