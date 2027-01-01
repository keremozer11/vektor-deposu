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
	"slices"        // Contains, Clone
	"strconv"       // ParseUint, FormatUint
	"strings"       // Split, Join, Fields
	"sync"          // Mutex, RWMutex
	"time"          // Second

	"google.golang.org/grpc" // CallOption, WaitForReady

	"vektordeposu/kumepb" // KaydetIstek, GetirIstek, AraIstek, Sonuc
	"vektordeposu/vektor" // Sonuc, EnIyiK
)

// Yerlesim, kayıtların hangi düğümlerde saklanacağına karar veren ve kayıtları
// o düğümlerden geri toplayan katmandır. İstemci sunucusu (sunucu.go) yalnızca
// bu arayüzü kullanmaktadır; kume.conf'taki YERLESIM değeriyle seçilmektedir:
//
//	YERLESIM=basit   BasitYerlesim (basit_yerlesim.go): hazır, geçici
//	YERLESIM=shard   ShardYerlesim (aşağıda): R kopya, kalıcı katalog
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

// ShardYerlesim, kayıtları shard'lara bölmekte ve her kaydı R düğümde saklamaktadır:
//
//   - Shard haritası (id → shard → düğüm sırası) shard.go'dadır.
//   - Katalog, her kaydın GERÇEKTEN yazıldığı düğümleri tutmaktadır. Bellektedir ve
//     katalog.log'da kalıcıdır. Katalogda olmayan bir id, bir düğümde bulunsa bile
//     hiçbir cevapta görünmemektedir.
//   - Ekle kataloga yazmakta, Getir ve Sor katalogdan okumaktadır.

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

// Ekle, kaydı R düğüme ve kataloga yazmaktadır. nil ancak ikisi de kalıcı olduktan
// sonra döndürülmektedir.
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

	// 2. Kaydı R farklı düğüme yazma.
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

// ---------------------------------------------------------------- düğümlerle haberleşme

const (
	kaydetSuresi = 3 * time.Second // ADD: düğüm başına
	getirSuresi  = 1 * time.Second // GET: düğüm başına
	sorSuresi    = 2 * time.Second // ASK: bütün düğümler için

	sorPayi     = 50  // ASK'ta her düğümden k'ye ek olarak istenen sonuç
	dugumEnCokK = 100 // düğümün kabul ettiği en büyük k (dugum/sunucu.go)
)

// kopyalaraYaz, kaydı R farklı düğüme PARALEL yazmakta ve yazılan düğümlerin
// id'lerini döndürmektedir. Bir düğüm başarısız olduğu anda, diğerleri
// beklenmeden sıradaki yedeğe istek gönderilmektedir.
func (y *ShardYerlesim) kopyalaraYaz(ctx context.Context, id uint64, metin string, v []byte) ([]uint32, error) {
	adaylar := Adaylar(id, y.kume.Uyeler()) // canlı düğümler, tercih sırasıyla (shard.go)
	if len(adaylar) < y.kopya {
		return nil, ErrYetersizKopya
	}

	// Erken dönülürse yoldaki istekler iptal edilmektedir.
	ctx, iptal := context.WithCancel(ctx)
	defer iptal()

	type cevap struct {
		dugum uint32
		err   error
	}
	// Kanalda her adaya yer vardır: erken dönülse bile hiçbir goroutine
	// cevabını yazarken takılı kalmamaktadır.
	cevaplar := make(chan cevap, len(adaylar))
	gonder := func(u Uye) {
		go func() { cevaplar <- cevap{u.ID, y.dugumeKaydet(ctx, u.ID, id, metin, v)} }()
	}

	for _, u := range adaylar[:y.kopya] {
		gonder(u)
	}
	yedekler := adaylar[y.kopya:]

	// Yazılan + yoldaki istek sayısı her zaman R'dir; bu yüzden döngü, gelmeyecek
	// bir cevabı beklememektedir.
	var yazilan []uint32
	for len(yazilan) < y.kopya {
		c := <-cevaplar
		if c.err == nil {
			yazilan = append(yazilan, c.dugum)
			continue
		}
		log.Printf("id %d dugum-%d'e yazılamadı: %v", id, c.dugum, c.err)
		if len(yedekler) == 0 {
			return nil, ErrYetersizKopya
		}
		gonder(yedekler[0])
		yedekler = yedekler[1:]
	}
	return yazilan, nil
}

// dugumeKaydet, tek bir düğüme 3 saniye zaman aşımıyla Kaydet göndermektedir.
func (y *ShardYerlesim) dugumeKaydet(ctx context.Context, dugumID uint32, id uint64, metin string, v []byte) error {
	c, err := y.kume.Istemci(dugumID)
	if err != nil {
		return err
	}
	ctx, iptal := context.WithTimeout(ctx, kaydetSuresi)
	defer iptal()
	_, err = c.Kaydet(ctx, &kumepb.KaydetIstek{Id: id, Metin: metin, Vektor: v})
	return err
}

// Getir, kaydın metnini katalogda yazılı düğümlerden okumaktadır. Shard
// haritasına değil kataloga bakılmaktadır: kayıt yedeğe yazılmış ya da harita
// sonradan değişmiş olabilir.
func (y *ShardYerlesim) Getir(ctx context.Context, id uint64) (string, error) {
	y.mu.RLock()
	dugumler, kayitli := y.katalog[id] // katalogdaki dilim sonradan değiştirilmemektedir
	y.mu.RUnlock()
	if !kayitli {
		return "", ErrBulunamadi
	}

	var canli, olu []uint32
	for _, d := range dugumler {
		if u, ok := y.kume.Uye(d); ok && u.Canli {
			canli = append(canli, d)
		} else {
			olu = append(olu, d)
		}
	}

	// 1. tur: önce canlılar, sonra OLU görünenler (düğüm yeni dönmüş, kalp atışı
	// henüz gelmemiş olabilir). Kapalı bir düğüm beklemeden hata vermektedir.
	for _, d := range append(slices.Clone(canli), olu...) {
		if metin, err := y.dugumdenGetir(ctx, d, id); err == nil {
			return metin, nil
		}
	}
	// 2. tur: yeniden başlayan bir düğüm CANLI olduğu hâlde gRPC bağlantısı 1 sn
	// kadar kopuk kalabilmektedir. WaitForReady, hemen hata vermek yerine
	// bağlantının kurulmasını (en çok zaman aşımı kadar) beklemektedir.
	for _, d := range canli {
		if metin, err := y.dugumdenGetir(ctx, d, id, grpc.WaitForReady(true)); err == nil {
			return metin, nil
		}
	}
	return "", ErrErisilemez
}

// dugumdenGetir, kaydı tek bir düğümden 1 saniye zaman aşımıyla okumaktadır.
func (y *ShardYerlesim) dugumdenGetir(ctx context.Context, dugumID uint32, id uint64, secenek ...grpc.CallOption) (string, error) {
	c, err := y.kume.Istemci(dugumID)
	if err != nil {
		return "", err
	}
	ctx, iptal := context.WithTimeout(ctx, getirSuresi)
	defer iptal()
	g, err := c.Getir(ctx, &kumepb.GetirIstek{Id: id}, secenek...)
	if err != nil {
		return "", err
	}
	if !g.Bulundu {
		return "", ErrBulunamadi
	}
	return g.Metin, nil
}

// Sor, soru vektörünü bütün canlı düğümlere PARALEL göndermekte (scatter) ve
// gelen sonuçları birleştirmektedir (gather). Süresinde cevap vermeyen düğüm
// sorguyu bozmamakta, yalnızca cevapVeren sayısını düşürmektedir.
func (y *ShardYerlesim) Sor(ctx context.Context, v []byte, k int) ([]vektor.Sonuc, int, int, error) {
	canlilar := y.kume.CanliUyeler()
	ctx, iptal := context.WithTimeout(ctx, sorSuresi) // bütün düğümler için ortak süre
	defer iptal()

	// Katalogda olmayan artık kayıtlar aşağıda atılmaktadır. Geriye k'den az sonuç
	// kalmasın diye düğümlerden fazlası istenmektedir.
	istenen := uint32(min(k+sorPayi, dugumEnCokK))

	type cevap struct {
		dugum    uint32
		sonuclar []*kumepb.Sonuc
		err      error
	}
	cevaplar := make(chan cevap, len(canlilar))
	for _, u := range canlilar {
		go func() {
			c, err := y.kume.Istemci(u.ID)
			if err != nil {
				cevaplar <- cevap{dugum: u.ID, err: err}
				return
			}
			a, err := c.Ara(ctx, &kumepb.AraIstek{Vektor: v, K: istenen})
			cevaplar <- cevap{u.ID, a.GetSonuclar(), err}
		}()
	}

	var hepsi []vektor.Sonuc
	gorulen := map[uint64]bool{} // kopyalar aynı kaydı birden çok kez döndürmektedir
	cevapVeren := 0
	for range canlilar { // her düğümden tam bir cevap ya da hata gelmektedir
		c := <-cevaplar
		if c.err != nil {
			log.Printf("dugum-%d ASK'a cevap vermedi: %v", c.dugum, c.err)
			continue
		}
		cevapVeren++
		y.mu.RLock()
		for _, s := range c.sonuclar {
			// Kayıt katalogda yoksa ya da katalog onu bu düğümde göstermiyorsa,
			// yarım kalmış bir ADD'nin artığıdır.
			if gorulen[s.Id] || !slices.Contains(y.katalog[s.Id], c.dugum) {
				continue
			}
			gorulen[s.Id] = true
			hepsi = append(hepsi, vektor.Sonuc{ID: s.Id, Skor: s.Skor, Metin: s.Metin})
		}
		y.mu.RUnlock()
	}
	return vektor.EnIyiK(hepsi, k), cevapVeren, len(canlilar), nil
}

func (y *ShardYerlesim) Toplam() int {
	y.mu.RLock()
	defer y.mu.RUnlock()
	return len(y.katalog)
}
