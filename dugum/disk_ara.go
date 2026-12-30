package dugum

// disk_ara.go: vektor.dat dosyasının mmap ile belleğe bağlanması ve arama.
//
// Kurallar:
//   - vektor.dat, dosya boyundan daha büyük bir bellek alanına bağlanır (kapasite).
//     Kaydet'in write ile dosyanın sonuna eklediği kayıtlar bu alanda kendiliğinden
//     görünür, çünkü MAP_SHARED ile bağlanan alan dosyanın sayfa önbelleğini gösterir.
//   - Kapasite dolunca iki katı büyüklükte yeni bir alan bağlanır, eskisi kaldırılır.
//   - Dosya sonundan ötesi okunursa SIGBUS gelir. Bu yüzden yalnızca ilk
//     d.vektorSayisi kayıt okunur.
//   - Ara okuma kilidi (RLock), Kaydet yazma kilidi (Lock) alır. Böylece arama
//     sürerken bellek alanı kaldırılamaz.

import (
	"encoding/binary" // LittleEndian
	"math"            // Float32frombits
	"syscall"         // Mmap, Munmap

	"vektordeposu/vektor" // Boyut, Bayt, ErrBoyut, Sonuc, EnIyiK
)

// KayitBoyu: vektor.dat'taki bir kayıt = id (8 bayt) + 384 float32 (1536 bayt).
const KayitBoyu = 8 + vektor.Bayt // 1544

// ilkKapasite: ilk bağlanan bellek alanının boyu, 64 MB. Bu yalnızca adres ayırır;
// sayfalara dokunulmadıkça RAM harcanmaz.
const ilkKapasite = 64 * 1024 * 1024

// vektorleriBellegeBagla, vektor.dat'ı mmap ile belleğe bağlar.
// Üye 1, AcDiskDepo'da kurtarma bittikten sonra çağırır.
func (d *DiskDepo) vektorleriBellegeBagla() error {
	dosyaBilgisi, err := d.vektorDosya.Stat()
	if err != nil {
		return err
	}
	dosyaBoyu := int(dosyaBilgisi.Size())

	kapasite := ilkKapasite
	for kapasite < dosyaBoyu {
		kapasite = kapasite * 2
	}

	bellek, err := syscall.Mmap(int(d.vektorDosya.Fd()), 0, kapasite, syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	d.vektorBellegi = bellek
	d.vektorSayisi = dosyaBoyu / KayitBoyu
	return nil
}

// yeniKaydiAramayaEkle, yeni bir vektör vektor.dat'a yazılıp fsync edildikten sonra
// çağrılır ve o kaydı aramada görünür yapar. Gerekirse bellek alanını büyütür.
// Üye 1'in Kaydet'i çağırır; Kaydet bu sırada yazma kilidini tutuyor olmalıdır.
func (d *DiskDepo) yeniKaydiAramayaEkle() error {
	gerekenBoyut := (d.vektorSayisi + 1) * KayitBoyu

	if gerekenBoyut > len(d.vektorBellegi) {
		// Kapasite doldu: iki katı büyüklükte yeni alan bağla, eskisini kaldır.
		yeniKapasite := len(d.vektorBellegi) * 2
		for yeniKapasite < gerekenBoyut {
			yeniKapasite = yeniKapasite * 2
		}
		// Önce yenisi bağlanır; başarısız olursa eskisi bozulmadan kalır.
		yeniBellek, err := syscall.Mmap(int(d.vektorDosya.Fd()), 0, yeniKapasite, syscall.PROT_READ, syscall.MAP_SHARED)
		if err != nil {
			return err
		}
		syscall.Munmap(d.vektorBellegi)
		d.vektorBellegi = yeniBellek
	}

	d.vektorSayisi++
	return nil
}

// bellekBaginiKaldir, vektor.dat'ın bellek bağını kaldırır (munmap).
// Üye 1'in Kapat'ı çağırır.
func (d *DiskDepo) bellekBaginiKaldir() error {
	if d.vektorBellegi == nil {
		return nil
	}
	err := syscall.Munmap(d.vektorBellegi)
	d.vektorBellegi = nil
	return err
}

// Ara, sorguya en çok benzeyen k kaydı döndürür. Bütün kayıtlara tek tek bakılır.
func (d *DiskDepo) Ara(sorgu []float32, k int) ([]vektor.Sonuc, error) {
	if len(sorgu) != vektor.Boyut {
		return nil, vektor.ErrBoyut
	}
	if k <= 0 {
		return nil, nil
	}

	d.mu.RLock()
	enBenzerler := EnBenzerleriBul(d.vektorBellegi, d.vektorSayisi, sorgu, k)
	d.mu.RUnlock()

	// Metinleri metin.dat'tan oku. Kilit bırakıldıktan sonra yapılır, çünkü
	// Getir de kendi okuma kilidini alır.
	var sonuclar []vektor.Sonuc
	for _, sonuc := range enBenzerler {
		metin, bulundu, err := d.Getir(sonuc.ID)
		if err != nil {
			return nil, err
		}
		if bulundu {
			sonuc.Metin = metin
			sonuclar = append(sonuclar, sonuc)
		}
	}
	return sonuclar, nil
}

// EnBenzerleriBul, vektorVerisi içindeki ilk kayitSayisi kaydı tarar ve sorguya
// en çok benzeyen k tanesini döndürür. vektorVerisi, mmap ile bağlanmış ya da
// read ile okunmuş vektor.dat olabilir; M1 ölçümü iki yöntemi bu aynı
// fonksiyonla karşılaştırır.
// Bütün skorları saklayıp sıralamak yerine yalnızca en iyi k skor tutulur.
func EnBenzerleriBul(vektorVerisi []byte, kayitSayisi int, sorgu []float32, k int) []vektor.Sonuc {
	var enBenzerler []vektor.Sonuc
	enAzBenzerinYeri := 0 // enBenzerler listesinde en düşük skorlu sonucun sırası

	for i := 0; i < kayitSayisi; i++ {
		kayit := vektorVerisi[i*KayitBoyu : (i+1)*KayitBoyu]
		id := binary.LittleEndian.Uint64(kayit[0:8])

		// İç çarpım: vektörler birim uzunlukta olduğu için benzerlik skoru budur.
		var skor float32
		for j := 0; j < vektor.Boyut; j++ {
			sayininBitleri := binary.LittleEndian.Uint32(kayit[8+j*4:])
			skor += math.Float32frombits(sayininBitleri) * sorgu[j]
		}
		yeniSonuc := vektor.Sonuc{ID: id, Skor: skor}

		if len(enBenzerler) < k {
			// Liste henüz dolmadı: doğrudan ekle.
			enBenzerler = append(enBenzerler, yeniSonuc)
			enAzBenzerinYeri = enAzBenzeriBul(enBenzerler)
		} else if dahaBenzer(yeniSonuc, enBenzerler[enAzBenzerinYeri]) {
			// Liste dolu: yeni sonuç listedeki en kötüsünden iyiyse onun yerine geçer.
			enBenzerler[enAzBenzerinYeri] = yeniSonuc
			enAzBenzerinYeri = enAzBenzeriBul(enBenzerler)
		}
	}

	return vektor.EnIyiK(enBenzerler, k) // büyükten küçüğe sırala
}

// dahaBenzer: skoru büyük olan daha benzerdir; skorlar eşitse küçük id kazanır.
// vektor.EnIyiK de aynı kuralı kullanır, böylece sonuçlar her seferinde aynı çıkar.
func dahaBenzer(a, b vektor.Sonuc) bool {
	if a.Skor != b.Skor {
		return a.Skor > b.Skor
	}
	return a.ID < b.ID
}

// enAzBenzeriBul, listedeki en düşük skorlu sonucun sırasını döndürür.
func enAzBenzeriBul(liste []vektor.Sonuc) int {
	enAzBenzerinYeri := 0
	for i := 1; i < len(liste); i++ {
		if dahaBenzer(liste[enAzBenzerinYeri], liste[i]) {
			enAzBenzerinYeri = i
		}
	}
	return enAzBenzerinYeri
}
