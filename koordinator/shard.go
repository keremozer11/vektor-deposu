package koordinator

import (
	"encoding/binary" // LittleEndian
	"hash/fnv"        // New64a
)

// ShardSayisi sabittir; düğüm sayısından çok büyük seçilmiştir ki shard'lar
// 3–8 düğüme eşite yakın bölünebilsin.
const ShardSayisi = 256

// ShardBul, id → shard eşlemesidir. id doğrudan 256'ya bölünseydi 256, 512, 768...
// gibi id'lerin hepsi aynı shard'a düşerdi; hash bu tür örüntüleri dağıtmaktadır.
func ShardBul(id uint64) int {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], id)
	h := fnv.New64a()
	h.Write(b[:])
	return int(h.Sum64() % ShardSayisi)
}

// ShardSirasi, shard → düğüm atamasıdır: bütün üyeleri bu shard için tercih
// sırasına dizmektedir. İlk R düğüm shard'ın sahibi, kalanlar yedeğidir.
//
// uyeler id sırasıyla verilmelidir (kume.Uyeler() böyle döndürmektedir). Aynı
// üye listesi her zaman aynı sırayı verdiği için harita ayrıca saklanmamaktadır:
// koordinatör yeniden başlayınca uyeler.txt'den yeniden hesaplanmaktadır.
//
// Her adımda kalan düğümlerden biri seçilip listeden çıkarılmaktadır; seçimi
// shard numarasının sıradaki "basamağı" belirlemektedir. Böylece aynı birinci
// düğüme sahip shard'ların ikinci ve üçüncü düğümleri farklı olmakta, ölen bir
// düğümün yükü tek bir komşuya değil bütün düğümlere dağılmaktadır.
func ShardSirasi(shard int, uyeler []Uye) []Uye {
	kalan := append([]Uye(nil), uyeler...) // çağıranın listesi bozulmasın
	var sira []Uye
	for len(kalan) > 0 {
		i := shard % len(kalan)
		shard /= len(kalan)
		sira = append(sira, kalan[i])
		kalan = append(kalan[:i], kalan[i+1:]...)
	}
	return sira
}

// Adaylar, id'nin yazılabileceği CANLI düğümleri tercih sırasıyla döndürmektedir.
// Ekle ilk R tanesine yazmalı, başarısız olanın yerine sıradakini denemelidir.
//
// Üye listesi değişince sıra da değişebilir; bu yüzden kaydın GERÇEKTEN yazıldığı
// düğümler katalogda tutulmalı, Getir haritaya değil kataloga bakmalıdır.
func Adaylar(id uint64, uyeler []Uye) []Uye {
	var canli []Uye
	for _, u := range ShardSirasi(ShardBul(id), uyeler) {
		if u.Canli {
			canli = append(canli, u)
		}
	}
	return canli
}
