package dugum

// ★★★ BU DOSYA SİZİN YAZACAĞINIZ KISIMDIR (Görev A: sistem çağrılarıyla diske yazma) ★★★
//
// DiskDepo, Depo arayüzünü (depo.go) diske yazarak gerçekleştirmektedir. Düğüm
// "-depo disk" parametresiyle (docker-compose.yml'de DEPO=disk) bu depoyu kullanmaktadır.
// Bütün ayrıntılar ödev dokümanının "Görev A" bölümündedir. Özet:
//
// DOSYALAR (veri klasöründe, ikisi de yalnızca sona ekleme ile yazılmaktadır):
//
//	metin.dat   [id: uint64][uzunluk: uint32][crc32: uint32][metin: uzunluk bayt]
//	vektor.dat  [id: uint64][384 × float32]            (sabit 1544 bayt)
//
//	Bütün sayılar little-endian'dır. crc32, metin baytlarının IEEE CRC32 değeridir.
//
// KAYDET (yazma sırası değiştirilmemelidir):
//
//  1. metin.dat sonuna ekleyiniz → fsync
//  2. vektor.dat sonuna ekleyiniz → fsync
//  3. Ancak bundan sonra nil döndürünüz.
//
//	Aynı id ikinci kez gelirse diske yazmadan nil döndürünüz.
//
// AÇILIŞ (kill -9 sonrası kurtarma):
//
//  1. metin.dat'ı baştan okuyunuz, her kaydın CRC'sini doğrulayınız ve bellekte
//     id → dosya ofseti haritasını kurunuz. Sondaki yarım ya da bozuk kaydı
//     ftruncate ile kesiniz.
//  2. vektor.dat boyutu 1544'ün katı değilse sondaki yarım kaydı kesiniz.
//     (metin.dat'ta olmayan id'lerin vektörleri ne olacak? Kurgulayınız.)
//  3. vektor.dat'ı mmap ile belleğe eşleyiniz.
//
// ARA:
//
//	mmap edilmiş vektor.dat üzerinde brute-force iç çarpım yapınız (vektor.IcCarpim,
//	vektor.EnIyiK hazırdır). Dosya büyüdükçe eşlemenin nasıl genişletileceğini
//	kurgulayınız ve README'de açıklayınız. Ara sürerken Kaydet gelebilmektedir.
//
// Kullanılabilecek paketler: os, syscall, golang.org/x/sys/unix, encoding/binary,
// hash/crc32, sync. Hazır veritabanı kütüphanesi kullanılamaz.

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	metinBaslikBoyutu = 16
	vektorBoyutu      = 1536
	vektorKayitBoyutu = 1544
)

type DiskDepo struct {
	klasor      string
	mu          sync.RWMutex
	metinDosya  *os.File
	vektorDosya *os.File
	ofsetler    map[uint64]int64
	yazmaHatasi error

	// Üye 2: arama (disk_ara.go)
	vektorBellegi []byte // mmap ile belleğe bağlanmış vektor.dat
	vektorSayisi  int    // vektor.dat'taki kayıt sayısı
}

// AcDiskDepo, dosyalari acar ve kurtarma islemlerini yapar.
func AcDiskDepo(klasor string) (*DiskDepo, error) {
	if err := os.MkdirAll(klasor, 0755); err != nil {
		return nil, err
	}

	d := &DiskDepo{
		klasor:   klasor,
		ofsetler: make(map[uint64]int64),
	}

	var err error

	d.metinDosya, err = os.OpenFile(
		filepath.Join(klasor, "metin.dat"),
		os.O_CREATE|os.O_RDWR,
		0644,
	)
	if err != nil {
		return nil, err
	}

	d.vektorDosya, err = os.OpenFile(
		filepath.Join(klasor, "vektor.dat"),
		os.O_CREATE|os.O_RDWR,
		0644,
	)
	if err != nil {
		d.metinDosya.Close()
		return nil, err
	}

	if err := d.metinKurtar(); err != nil {
		d.Kapat()
		return nil, err
	}

	if err := d.vektorKurtar(); err != nil {
		d.Kapat()
		return nil, err
	}

	if err := d.tutarlilikKontrol(); err != nil {
		d.Kapat()
		return nil, err
	}

	// Kurtarma bitti: vektor.dat'i arama icin bellege bagla (Uye 2, disk_ara.go).
	if err := d.vektorleriBellegeBagla(); err != nil {
		d.Kapat()
		return nil, err
	}

	return d, nil
}

// metinKurtar, metin kayitlarini CRC32 ile dogrular.
func (d *DiskDepo) metinKurtar() error {
	bilgi, err := d.metinDosya.Stat()
	if err != nil {
		return err
	}

	boyut := bilgi.Size()
	var ofset int64

	baslik := make([]byte, metinBaslikBoyutu)

	for ofset < boyut {
		if boyut-ofset < metinBaslikBoyutu {
			break
		}

		if _, err := d.metinDosya.ReadAt(baslik, ofset); err != nil {
			return err
		}

		id := binary.LittleEndian.Uint64(baslik[0:8])
		uzunluk := binary.LittleEndian.Uint32(baslik[8:12])
		crc := binary.LittleEndian.Uint32(baslik[12:16])

		if int64(uzunluk) > boyut-ofset-metinBaslikBoyutu {
			break
		}

		// Metni parcalar halinde okuyarak CRC hesapla.
		h := crc32.NewIEEE()
		okuyucu := io.NewSectionReader(
			d.metinDosya,
			ofset+metinBaslikBoyutu,
			int64(uzunluk),
		)

		if _, err := io.Copy(h, okuyucu); err != nil {
			return err
		}

		if h.Sum32() != crc {
			break
		}

		if _, varMi := d.ofsetler[id]; varMi {
			return fmt.Errorf("tekrar eden metin ID: %d", id)
		}

		d.ofsetler[id] = ofset
		ofset += metinBaslikBoyutu + int64(uzunluk)
	}

	if ofset < boyut {
		if err := d.metinDosya.Truncate(ofset); err != nil {
			return err
		}

		return d.metinDosya.Sync()
	}

	return nil
}

// vektorKurtar, yarim veya metin karsiligi olmayan
// sondaki vektor kayitlarini temizler.
func (d *DiskDepo) vektorKurtar() error {
	bilgi, err := d.vektorDosya.Stat()
	if err != nil {
		return err
	}

	boyut := bilgi.Size()
	saglamBoyut := boyut - boyut%vektorKayitBoyutu

	idBayt := make([]byte, 8)
	eksikMetin := false
	gorulen := make(map[uint64]bool)

	for ofset := int64(0); ofset < boyut-boyut%vektorKayitBoyutu; ofset += vektorKayitBoyutu {
		if _, err := d.vektorDosya.ReadAt(idBayt, ofset); err != nil {
			return err
		}

		id := binary.LittleEndian.Uint64(idBayt)

		if _, varMi := d.ofsetler[id]; !varMi {
			if !eksikMetin {
				saglamBoyut = ofset
				eksikMetin = true
			}
			continue
		}

		if eksikMetin {
			return fmt.Errorf("vektor dosyasinda ara kayit tutarsizligi: %d", id)
		}

		if gorulen[id] {
			return fmt.Errorf("tekrar eden vektor ID: %d", id)
		}

		gorulen[id] = true
	}

	if saglamBoyut < boyut {
		if err := d.vektorDosya.Truncate(saglamBoyut); err != nil {
			return err
		}

		return d.vektorDosya.Sync()
	}

	return nil
}

// tutarlilikKontrol, vektoru yazilmamis sondaki
// metin kayitlarini temizler.
func (d *DiskDepo) tutarlilikKontrol() error {
	bilgi, err := d.vektorDosya.Stat()
	if err != nil {
		return err
	}

	gecerli := make(map[uint64]bool)
	idBayt := make([]byte, 8)

	for ofset := int64(0); ofset < bilgi.Size(); ofset += vektorKayitBoyutu {
		if _, err := d.vektorDosya.ReadAt(idBayt, ofset); err != nil {
			return err
		}

		id := binary.LittleEndian.Uint64(idBayt)
		gecerli[id] = true
	}

	metinBilgi, err := d.metinDosya.Stat()
	if err != nil {
		return err
	}

	kesim := metinBilgi.Size()

	for id, ofset := range d.ofsetler {
		if !gecerli[id] && ofset < kesim {
			kesim = ofset
		}
	}

	for id, ofset := range d.ofsetler {
		if ofset >= kesim && gecerli[id] {
			return fmt.Errorf("tutarsiz kayit: %d", id)
		}
	}

	if kesim < metinBilgi.Size() {
		if err := d.metinDosya.Truncate(kesim); err != nil {
			return err
		}

		if err := d.metinDosya.Sync(); err != nil {
			return err
		}

		for id, ofset := range d.ofsetler {
			if ofset >= kesim {
				delete(d.ofsetler, id)
			}
		}
	}

	return nil
}

// Kaydet, once metni sonra vektoru kalici olarak yazar.
func (d *DiskDepo) Kaydet(id uint64, metin string, v []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, varMi := d.ofsetler[id]; varMi {
		return nil
	}

	if d.yazmaHatasi != nil {
		return d.yazmaHatasi
	}

	if len(v) != vektorBoyutu {
		return fmt.Errorf("gecersiz vektor boyutu: %d", len(v))
	}

	if uint64(len(metin)) > uint64(^uint32(0)) {
		return fmt.Errorf("metin cok uzun")
	}

	metinBilgi, err := d.metinDosya.Stat()
	if err != nil {
		return err
	}

	vektorBilgi, err := d.vektorDosya.Stat()
	if err != nil {
		return err
	}

	metinOfset := metinBilgi.Size()
	vektorOfset := vektorBilgi.Size()

	// Metin kaydini hazirla.
	metinBayt := []byte(metin)
	kayit := make([]byte, metinBaslikBoyutu+len(metinBayt))

	binary.LittleEndian.PutUint64(kayit[0:8], id)
	binary.LittleEndian.PutUint32(kayit[8:12], uint32(len(metinBayt)))
	binary.LittleEndian.PutUint32(kayit[12:16], crc32.ChecksumIEEE(metinBayt))

	copy(kayit[16:], metinBayt)

	// Vektor kaydini hazirla.
	vektorKayit := make([]byte, vektorKayitBoyutu)
	binary.LittleEndian.PutUint64(vektorKayit[0:8], id)
	copy(vektorKayit[8:], v)

	// 1. Metni yaz.
	if n, err := d.metinDosya.WriteAt(kayit, metinOfset); err != nil || n != len(kayit) {
		if err == nil {
			err = io.ErrShortWrite
		}
		d.yazmaHatasi = err
		return err
	}

	// 2. Metni diske aktar.
	if err := d.metinDosya.Sync(); err != nil {
		d.yazmaHatasi = err
		return err
	}

	// 3. Vektoru yaz.
	if n, err := d.vektorDosya.WriteAt(vektorKayit, vektorOfset); err != nil || n != len(vektorKayit) {
		if err == nil {
			err = io.ErrShortWrite
		}
		d.yazmaHatasi = err
		return err
	}

	// 4. Vektoru diske aktar.
	if err := d.vektorDosya.Sync(); err != nil {
		d.yazmaHatasi = err
		return err
	}

	// 5. Kayit artik kalici.
	d.ofsetler[id] = metinOfset

	// 6. Kaydi aramada gorunur yap (Uye 2, disk_ara.go).
	return d.yeniKaydiAramayaEkle()
}

// Getir, ID'ye ait metni diskten okur.
func (d *DiskDepo) Getir(id uint64) (string, bool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	ofset, varMi := d.ofsetler[id]
	if !varMi {
		return "", false, nil
	}

	baslik := make([]byte, metinBaslikBoyutu)

	if _, err := d.metinDosya.ReadAt(baslik, ofset); err != nil {
		return "", false, err
	}

	if binary.LittleEndian.Uint64(baslik[0:8]) != id {
		return "", false, fmt.Errorf("kayit ID uyusmazligi")
	}

	uzunluk := binary.LittleEndian.Uint32(baslik[8:12])
	crc := binary.LittleEndian.Uint32(baslik[12:16])

	bilgi, err := d.metinDosya.Stat()
	if err != nil {
		return "", false, err
	}

	if int64(uzunluk) > bilgi.Size()-ofset-metinBaslikBoyutu {
		return "", false, fmt.Errorf("eksik metin kaydi")
	}

	metin := make([]byte, uzunluk)

	if _, err := d.metinDosya.ReadAt(metin, ofset+metinBaslikBoyutu); err != nil {
		return "", false, err
	}

	if crc32.ChecksumIEEE(metin) != crc {
		return "", false, fmt.Errorf("CRC32 hatasi: %d", id)
	}

	return string(metin), true, nil
}

// Ara, disk_ara.go dosyasindadir (Uye 2).

// Sayi, tamamlanmis kayitlarin sayisini dondurur.
func (d *DiskDepo) Sayi() int {
	d.mu.RLock()
	defer d.mu.RUnlock()

	return len(d.ofsetler)
}

// Kapat, acik dosyalari kapatir.
func (d *DiskDepo) Kapat() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	// Once vektor.dat'in bellek bagini kaldir (Uye 2, disk_ara.go).
	d.bellekBaginiKaldir()

	err1 := d.metinDosya.Close()
	err2 := d.vektorDosya.Close()

	if err1 != nil {
		return err1
	}

	return err2
}
