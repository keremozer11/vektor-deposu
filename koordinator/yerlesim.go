package koordinator

import (
	"bytes"         // IndexByte
	"context"       // Context, WithTimeout
	"errors"        // New
	"fmt"           // Errorf, Sprintf
	"hash/crc32"    // ChecksumIEEE
	"log"           // Printf
	"os"            // OpenFile, ReadFile, Open
	"path/filepath" // Join
	"strconv"       // ParseUint, FormatUint
	"strings"       // Split, Join, Fields
	"sync"          // Mutex, RWMutex

	"vektordeposu/vektor" // Sonuc
)

// Yerlesim, kayıtların hangi düğümlerde saklanacağına karar veren ve kayıtları
// o düğümlerden geri toplayan katmandır. İstemci sunucusu (sunucu.go) yalnızca
// bu arayüzü kullanmaktadır; kume.conf'taki YERLESIM değeriyle seçilmektedir:
//
//	YERLESIM=basit   BasitYerlesim (basit_yerlesim.go): hazır, geçici
//	YERLESIM=shard   ShardYerlesim (aşağıda): ★ sizin yazacağınız
type Yerlesim interface {
	// Ekle, kaydı R düğüme yazmaktadır. nil döndüyse kayıt R düğümde fsync ile
	// yazılmış ve katalog da diske fsync ile yazılmıştır ("OK bir sözdür").
	// Hatalar: ErrVar, ErrYetersizKopya.
	Ekle(ctx context.Context, id uint64, metin string, v []byte) error

	// Getir, kaydın metnini kopyaların bulunduğu düğümlerden okumaktadır.
	// Hatalar: ErrBulunamadi (katalogda yok), ErrErisilemez (bütün kopyalar ölü).
	Getir(ctx context.Context, id uint64) (string, error)

	// Sor, soru vektörüne en yakın k kaydı bulmaktadır. cevapVeren/sorgulanan,
	// istemciye "RESULTS n 4/5" biçiminde bildirilmektedir.
	Sor(ctx context.Context, v []byte, k int) (sonuclar []vektor.Sonuc, cevapVeren, sorgulanan int, err error)

	// Toplam, katalogdaki kayıt sayısıdır (STATS çıktısının TOPLAM satırı).
	Toplam() int
}

var (
	ErrVar           = errors.New("VAR")
	ErrYetersizKopya = errors.New("YETERSIZ_KOPYA")
	ErrBulunamadi    = errors.New("NOT_FOUND")
	ErrErisilemez    = errors.New("ERISILEMEZ")
	ErrYapilmadi     = errors.New("henüz yazılmadı")
)

// ★★★ BURADAN SONRASI SİZİN YAZACAĞINIZ KISIMDIR (Görev B: shard koordinasyonu) ★★★
//
// ShardYerlesim, kayıtları shard'lara bölmekte ve her shard'ı R düğümde
// saklamaktadır. Ayrıntılar ödev dokümanının "Görev B" bölümündedir. Özet:
//
//   - Shard haritası: hangi shard hangi düğümlerde? Shard sayısını, id → shard
//     eşlemesini ve yeni katılan düğümlerin nasıl kullanılacağını kurgulayınız.
//     Yük dengesi ölçütü: 10.000 ADD sonrasında her düğümdeki kayıt sayısı
//     ortalamanın ±%20'si içinde olmalıdır.
//   - Ekle: id katalogda varsa ErrVar. Aynı id için eşzamanlı iki Ekle'den yalnızca
//     biri başarılı olmalıdır. R düğüme Kaydet isteklerini PARALEL gönderiniz
//     (zaman aşımı 3 sn); başarısız olanların yerine başka canlı düğüm deneyiniz.
//     R onay toplanamazsa ErrYetersizKopya. R onay geldiyse katalog.log'a ekleyiniz
//     → fsync → nil.
//   - Katalog: katalog.log yalnızca sona ekleme ile yazılmaktadır, biçimi sizin
//     tasarımınızdır. Koordinatör kill -9 ile öldürülüp yeniden başlatıldığında
//     katalog diskten yüklenmelidir. Katalogda olmayan bir id, bir düğümde bulunsa
//     bile hiçbir cevapta görünmemelidir.
//   - Getir: kopyaları sırayla deneyiniz (canlılar önce, her biri 1 sn zaman aşımı).
//     Hiçbiri cevap vermezse ErrErisilemez.
//   - Sor: bütün canlı düğümlere PARALEL sorunuz (zaman aşımı 2 sn), sonuçları
//     birleştiriniz, aynı id'yi bir kez sayınız, katalogda olmayanları atınız,
//     en iyi k taneyi döndürünüz (vektor.EnIyiK hazırdır).
//
// Düğümlerin listesi ve onlara gRPC istemcisi kume.go'dadır:
// kume.CanliUyeler(), kume.Uye(id), kume.Istemci(id).

const katalogAd = "katalog.log"

type ShardYerlesim struct {
	kume  *Kume
	kopya int    // R
	veri  string // katalog.log'un klasörü
	// mu, katalog ve bekleyen haritalarını korumaktadır. Ağ ya da disk
	// beklenirken tutulmamaktadır.
	mu       sync.RWMutex
	katalog  map[uint64][]uint32 // id → kaydın bulunduğu düğümler
	bekleyen map[uint64]bool     // şu anda eklenmekte olan id'ler

	// dosyaMu, katalog.log'a aynı anda tek satır yazılmasını sağlamaktadır.
	dosyaMu   sync.Mutex
	dosya     *os.File
	dosyaHata error // bir yazma/fsync hatasından sonra yeni ADD kabul edilmemektedir
}

// ---------------------------------------------------------------- katalog.log
//
// Her kayıt bir satırdır:  <id> <düğüm,düğüm,...> <crc32>\n
// Örnek:                   42 3,5 9a0b1c2d
// crc32, satırın ondan önceki kısmının ("42 3,5") IEEE CRC32 değeridir.

func satirYap(id uint64, dugumler []uint32) string {
	d := make([]string, len(dugumler))
	for i, x := range dugumler {
		d[i] = strconv.FormatUint(uint64(x), 10)
	}
	govde := fmt.Sprintf("%d %s", id, strings.Join(d, ","))
	return fmt.Sprintf("%s %08x\n", govde, crc32.ChecksumIEEE([]byte(govde)))
}

// satirCoz, satirYap'ın tersidir. Satır bozuksa false döndürmektedir.
func satirCoz(satir string) (id uint64, dugumler []uint32, ok bool) {
	p := strings.Fields(satir)
	if len(p) != 3 {
		return 0, nil, false
	}
	id, err := strconv.ParseUint(p[0], 10, 64)
	if err != nil {
		return 0, nil, false
	}
	for _, x := range strings.Split(p[1], ",") {
		n, err := strconv.ParseUint(x, 10, 32)
		if err != nil {
			return 0, nil, false
		}
		dugumler = append(dugumler, uint32(n))
	}
	// Satır yeniden üretilip karşılaştırılmaktadır; CRC de böylece doğrulanmaktadır.
	return id, dugumler, satirYap(id, dugumler) == satir+"\n"
}

// katalogYukle, katalog.log'u baştan okumakta ve sondaki yarım satırı kesmektedir.
func (y *ShardYerlesim) katalogYukle() error {
	b, err := os.ReadFile(y.dosya.Name())
	if err != nil {
		return err
	}
	saglam := 0 // buraya kadar olan baytlar doğrulanmıştır
	for saglam < len(b) {
		n := bytes.IndexByte(b[saglam:], '\n')
		if n < 0 {
			break // satır sonu yok: yazılırken kill -9 gelmiştir
		}
		id, dugumler, ok := satirCoz(string(b[saglam : saglam+n]))
		if !ok {
			if saglam+n+1 < len(b) {
				// Çökme yalnızca son satırı bozabilir. Ortadaki bir bozukluk disk
				// hatasıdır; kesmek, OK almış sonraki kayıtları silmek olurdu.
				return fmt.Errorf("%s: %d. baytta bozuk satır", y.dosya.Name(), saglam)
			}
			break
		}
		y.katalog[id] = dugumler
		saglam += n + 1
	}
	if saglam == len(b) {
		return nil
	}
	log.Printf("%s: sondaki %d baytlık yarım satır kesiliyor", y.dosya.Name(), len(b)-saglam)
	if err := y.dosya.Truncate(int64(saglam)); err != nil { // ftruncate(2)
		return err
	}
	return y.dosya.Sync()
}

// katalogaYaz, kaydı katalog.log'un sonuna ekleyip fsync yapmaktadır.
func (y *ShardYerlesim) katalogaYaz(id uint64, dugumler []uint32) error {
	y.dosyaMu.Lock()
	defer y.dosyaMu.Unlock()
	if y.dosyaHata != nil {
		return y.dosyaHata
	}
	_, err := y.dosya.WriteString(satirYap(id, dugumler)) // write(2)
	if err == nil {
		err = y.dosya.Sync() // fsync(2)
	}
	if err != nil {
		// Dosyanın sonu artık güvenilir değildir (yarım satır kalmış olabilir);
		// arkasına yazmaya devam edilmemektedir. Yeniden başlatınca onarılmaktadır.
		y.dosyaHata = fmt.Errorf("katalog yazılamıyor: %w", err)
	}
	return y.dosyaHata
}

// YeniShardYerlesim, katalogu diskten yükleyip yerleşimi hazırlamaktadır.
func YeniShardYerlesim(kume *Kume, kopya int, veri string) (*ShardYerlesim, error) {
	yol := filepath.Join(veri, katalogAd)
	f, err := os.OpenFile(yol, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	// Klasöre fsync: yeni oluşturulan dosyanın adı da kalıcı olmalıdır.
	k, err := os.Open(veri)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	if err := k.Sync(); err != nil {
		return nil, err
	}
	y := &ShardYerlesim{kume: kume, kopya: kopya, veri: veri, dosya: f,
		katalog: map[uint64][]uint32{}, bekleyen: map[uint64]bool{}}
	if err := y.katalogYukle(); err != nil {
		return nil, err
	}
	log.Printf("%d kayıt %s dosyasından yüklendi", len(y.katalog), yol)
	return y, nil
}

func (y *ShardYerlesim) Ekle(ctx context.Context, id uint64, metin string, v []byte) error {
	// 1. Id'yi ayırtma. Kontrol ve işaretleme aynı kilit altındadır; bu yüzden aynı
	// id için eşzamanlı iki Ekle'den yalnızca biri buradan geçebilmektedir.
	y.mu.Lock()
	if _, kayitli := y.katalog[id]; kayitli || y.bekleyen[id] {
		y.mu.Unlock()
		return ErrVar
	}
	y.bekleyen[id] = true
	y.mu.Unlock()
	defer func() {
		y.mu.Lock()
		delete(y.bekleyen, id)
		y.mu.Unlock()
	}()

	// 2. Kaydı R düğüme yazma (Kerem'in kısmı).
	yazilan, err := y.kopyalaraYaz(ctx, id, metin, v)
	if err != nil {
		return err
	}

	// 3. Önce diskteki katalog (fsync), sonra bellekteki katalog, en son OK.
	if err := y.katalogaYaz(id, yazilan); err != nil {
		return err
	}
	y.mu.Lock()
	y.katalog[id] = yazilan
	y.mu.Unlock()
	return nil
}

// ---------------------------------------------------------------- Kerem'in kısmı (B1, B3)

// kopyalaraYaz, kaydı R canlı düğüme PARALEL yazmalı (zaman aşımı 3 sn), başarısız
// olanın yerine sıradaki adayı denemeli (Adaylar, shard.go) ve kaydın GERÇEKTEN
// yazıldığı düğümleri döndürmelidir. R onay toplanamazsa ErrYetersizKopya.
func (y *ShardYerlesim) kopyalaraYaz(ctx context.Context, id uint64, metin string, v []byte) ([]uint32, error) {
	// TODO (Kerem)
	return nil, ErrYapilmadi
}

// Getir: y.katalog[id] düğümlerini sırayla denemelidir (canlılar önce, her biri 1 sn).
// y.katalog okunurken y.mu.RLock tutulmalı, ağ beklenirken tutulmamalıdır.
func (y *ShardYerlesim) Getir(ctx context.Context, id uint64) (string, error) {
	// TODO (Kerem)
	return "", ErrYapilmadi
}

// Sor: bütün canlı düğümlere paralel sormalı (2 sn), aynı id'yi bir kez saymalı,
// katalogda olmayanları atmalıdır.
func (y *ShardYerlesim) Sor(ctx context.Context, v []byte, k int) ([]vektor.Sonuc, int, int, error) {
	// TODO (Kerem)
	return nil, 0, 0, ErrYapilmadi
}

func (y *ShardYerlesim) Toplam() int {
	y.mu.RLock()
	defer y.mu.RUnlock()
	return len(y.katalog)
}
