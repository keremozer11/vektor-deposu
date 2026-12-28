package koordinator

import (
	"fmt"
	"testing"
)

func testUyeleri(n int) []Uye {
	var l []Uye
	for i := 1; i <= n; i++ {
		l = append(l, Uye{ID: uint32(i), Canli: true})
	}
	return l
}

// dagit, 10.000 kaydı R=2 ile dağıtıp ölçütü (ortalamanın ±%20'si) denetlemektedir.
func dagit(t *testing.T, uyeler []Uye, carpan uint64) {
	t.Helper()
	const kayit, r = 10000, 2
	sayac := map[uint32]int{}
	for i := uint64(1); i <= kayit; i++ {
		a := Adaylar(i*carpan, uyeler)
		for _, u := range a[:r] {
			sayac[u.ID]++
		}
	}
	canli := 0
	for _, u := range uyeler {
		if u.Canli {
			canli++
		}
	}
	ort := float64(kayit*r) / float64(canli)
	for _, u := range uyeler {
		oran := float64(sayac[u.ID]) / ort
		t.Logf("dugum-%d canli=%v %d kayıt (ortalamanın %.2f katı)", u.ID, u.Canli, sayac[u.ID], oran)
		if u.Canli && (oran < 0.8 || oran > 1.2) {
			t.Errorf("dugum-%d ölçütün dışında: %.2f", u.ID, oran)
		}
	}
}

func TestYukDengesi(t *testing.T) {
	for n := 3; n <= 8; n++ {
		for _, carpan := range []uint64{1, 256} { // 1,2,3... ve 256,512,768...
			t.Run(fmt.Sprintf("%d-dugum-carpan-%d", n, carpan), func(t *testing.T) {
				dagit(t, testUyeleri(n), carpan)
			})
		}
	}
}

func TestOluDugumunYukuDagilir(t *testing.T) {
	for olu := 0; olu < 5; olu++ {
		uyeler := testUyeleri(5)
		uyeler[olu].Canli = false
		dagit(t, uyeler, 1)
	}
}

// Her shard'ın sırasında her düğüm tam bir kez bulunmalıdır; aksi hâlde iki
// kopya aynı düğüme yazılabilir.
func TestSiradaTekrarYok(t *testing.T) {
	for n := 0; n <= 8; n++ {
		for s := 0; s < ShardSayisi; s++ {
			gorulen := map[uint32]bool{}
			for _, u := range ShardSirasi(s, testUyeleri(n)) {
				gorulen[u.ID] = true
			}
			if len(gorulen) != n || len(ShardSirasi(s, testUyeleri(n))) != n {
				t.Fatalf("n=%d shard=%d: %d farklı düğüm", n, s, len(gorulen))
			}
		}
	}
}
