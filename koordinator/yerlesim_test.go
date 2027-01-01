package koordinator

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	"vektordeposu/kumepb"
	"vektordeposu/vektor"
)

// sahteDugum, Kaydet'e istenen biçimde cevap veren bir depolama düğümüdür.
type sahteDugum struct {
	kumepb.UnimplementedDugumServer
	hata  error         // nil değilse Kaydet bu hatayı döndürmektedir
	bekle time.Duration // Kaydet cevap vermeden önce bu kadar beklemektedir
	mu    sync.Mutex
	metin map[uint64]string
	cagri int

	adres  string
	sunucu *grpc.Server
}

// ayarla, düğümün bundan sonraki isteklere nasıl davranacağını belirlemektedir.
func (d *sahteDugum) ayarla(bekle time.Duration, hata error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.bekle, d.hata = bekle, hata
}

// davran, ayarlanan süre kadar beklemekte ve ayarlanan hatayı döndürmektedir.
func (d *sahteDugum) davran(ctx context.Context) error {
	d.mu.Lock()
	bekle, hata := d.bekle, d.hata
	d.mu.Unlock()
	select {
	case <-time.After(bekle):
		return hata
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *sahteDugum) Kaydet(ctx context.Context, r *kumepb.KaydetIstek) (*kumepb.KaydetCevap, error) {
	d.mu.Lock()
	d.cagri++
	d.mu.Unlock()
	if err := d.davran(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.metin[r.Id] = r.Metin
	d.mu.Unlock()
	return &kumepb.KaydetCevap{}, nil
}

func (d *sahteDugum) Getir(ctx context.Context, r *kumepb.GetirIstek) (*kumepb.GetirCevap, error) {
	if err := d.davran(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cagri++
	m, ok := d.metin[r.Id]
	return &kumepb.GetirCevap{Bulundu: ok, Metin: m}, nil
}

// Ara, skor olarak 1/id kullanmaktadır: küçük id her zaman daha yakındır.
func (d *sahteDugum) Ara(ctx context.Context, r *kumepb.AraIstek) (*kumepb.AraCevap, error) {
	if err := d.davran(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var s []vektor.Sonuc
	for id, m := range d.metin {
		s = append(s, vektor.Sonuc{ID: id, Skor: 1 / float32(id), Metin: m})
	}
	c := &kumepb.AraCevap{}
	for _, x := range vektor.EnIyiK(s, int(r.K)) {
		c.Sonuclar = append(c.Sonuclar, &kumepb.Sonuc{Id: x.ID, Skor: x.Skor, Metin: x.Metin})
	}
	return c, nil
}

func (d *sahteDugum) var_(id uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.metin[id]
	return ok
}

// baslat, düğümü d.adres'te çalıştırmaktadır. Durdurulan düğüm aynı adreste yeniden
// başlatılabilmektedir.
func (d *sahteDugum) baslat(t *testing.T) {
	t.Helper()
	ln, err := net.Listen("tcp", d.adres)
	if err != nil {
		t.Fatal(err)
	}
	d.adres = ln.Addr().String()
	d.sunucu = grpc.NewServer()
	kumepb.RegisterDugumServer(d.sunucu, d)
	go d.sunucu.Serve(ln)
}

// testKumesi, n sahte düğümlü (id'ler 1..n, hepsi CANLI) bir ShardYerlesim kurmaktadır.
func testKumesi(t *testing.T, n int) (*ShardYerlesim, map[uint32]*sahteDugum) {
	t.Helper()
	kume := &Kume{uyeler: map[uint32]*uyeKaydi{}, baglanti: map[string]*grpc.ClientConn{}}
	dugumler := map[uint32]*sahteDugum{}
	for i := 1; i <= n; i++ {
		d := &sahteDugum{metin: map[uint64]string{}, adres: "127.0.0.1:0"}
		d.baslat(t)
		t.Cleanup(func() { d.sunucu.Stop() })
		id := uint32(i)
		dugumler[id] = d
		kume.uyeler[id] = &uyeKaydi{Uye: Uye{ID: id, Adres: d.adres, Canli: true}}
	}
	y, err := YeniShardYerlesim(kume, 2, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { y.dosya.Close() })
	return y, dugumler
}

// kopyaDenetle, katalogda R farklı düğüm bulunduğunu ve kaydın o düğümlerde
// gerçekten var olduğunu doğrulamaktadır.
func kopyaDenetle(t *testing.T, y *ShardYerlesim, dugumler map[uint32]*sahteDugum, id uint64) {
	t.Helper()
	k := y.katalog[id]
	if len(k) != 2 || k[0] == k[1] {
		t.Fatalf("id %d: 2 farklı düğüm bekleniyordu, katalog: %v", id, k)
	}
	for _, d := range k {
		if !dugumler[d].var_(id) {
			t.Fatalf("id %d katalogda dugum-%d'de görünüyor ama orada yok", id, d)
		}
	}
}

func TestEkleTercihEdilenDugumlereYazar(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	for id := uint64(1); id <= 50; id++ {
		if err := y.Ekle(context.Background(), id, "metin", nil); err != nil {
			t.Fatal(err)
		}
		kopyaDenetle(t, y, dugumler, id)
		for _, u := range Adaylar(id, y.kume.Uyeler())[:2] {
			if !dugumler[u.ID].var_(id) {
				t.Fatalf("id %d haritadaki dugum-%d'ye yazılmadı", id, u.ID)
			}
		}
	}
}

func TestEkleHataVerenDugumunYerineYedek(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	a := Adaylar(1, y.kume.Uyeler())
	dugumler[a[0].ID].ayarla(0, errors.New("disk dolu"))
	dugumler[a[2].ID].ayarla(0, errors.New("disk dolu")) // ilk yedek de bozuk
	if err := y.Ekle(context.Background(), 1, "metin", nil); err != nil {
		t.Fatal(err)
	}
	kopyaDenetle(t, y, dugumler, 1)
	if !dugumler[a[3].ID].var_(1) {
		t.Fatal("ikinci yedeğe yazılmadı")
	}
}

// Yavaş bir düğüm, hata veren diğerinin yedeğe geçmesini geciktirmemelidir.
func TestEkleYedegeHemenGecer(t *testing.T) {
	y, dugumler := testKumesi(t, 3)
	a := Adaylar(1, y.kume.Uyeler())
	dugumler[a[0].ID].ayarla(0, errors.New("disk dolu"))
	dugumler[a[1].ID].ayarla(700*time.Millisecond, nil)
	dugumler[a[2].ID].ayarla(700*time.Millisecond, nil)
	basla := time.Now()
	if err := y.Ekle(context.Background(), 1, "metin", nil); err != nil {
		t.Fatal(err)
	}
	if s := time.Since(basla); s > 1200*time.Millisecond { // ardışık olsaydı en az 1,4 sn
		t.Fatalf("%v sürdü", s)
	}
}

func TestEkleDonanDugum(t *testing.T) {
	y, dugumler := testKumesi(t, 3)
	a := Adaylar(1, y.kume.Uyeler())
	dugumler[a[0].ID].ayarla(time.Hour, nil)
	basla := time.Now()
	if err := y.Ekle(context.Background(), 1, "metin", nil); err != nil {
		t.Fatal(err)
	}
	kopyaDenetle(t, y, dugumler, 1)
	if s := time.Since(basla); s < 2900*time.Millisecond || s > 4*time.Second {
		t.Fatalf("3 sn zaman aşımı bekleniyordu, %v sürdü", s)
	}
}

func TestEkleYetersizKopya(t *testing.T) {
	y, dugumler := testKumesi(t, 3)
	for _, d := range dugumler {
		d.ayarla(0, errors.New("disk dolu"))
	}
	if err := y.Ekle(context.Background(), 1, "metin", nil); !errors.Is(err, ErrYetersizKopya) {
		t.Fatalf("ErrYetersizKopya bekleniyordu: %v", err)
	}
	if y.Toplam() != 0 {
		t.Fatal("başarısız kayıt kataloga girdi")
	}
	// Başarısız id ayrılmış kalmamalı, sonra yeniden eklenebilmelidir.
	for _, d := range dugumler {
		d.ayarla(0, nil)
	}
	if err := y.Ekle(context.Background(), 1, "metin", nil); err != nil {
		t.Fatal(err)
	}

	// Tek canlı düğüm varken hiçbir düğüme yazılmamalıdır.
	y2, d2 := testKumesi(t, 2)
	y2.kume.uyeler[2].Canli = false
	if err := y2.Ekle(context.Background(), 1, "metin", nil); !errors.Is(err, ErrYetersizKopya) {
		t.Fatalf("ErrYetersizKopya bekleniyordu: %v", err)
	}
	if d2[1].cagri != 0 {
		t.Fatal("R canlı düğüm yokken yazıldı")
	}
}

func TestEkleAyniIdEszamanli(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	hatalar := make(chan error, 20)
	for range 20 {
		go func() { hatalar <- y.Ekle(context.Background(), 1, "metin", nil) }()
	}
	ok := 0
	for range 20 {
		if err := <-hatalar; err == nil {
			ok++
		} else if !errors.Is(err, ErrVar) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d Ekle başarılı oldu, 1 olmalıydı", ok)
	}
	kopyaDenetle(t, y, dugumler, 1)
}

func doldur(t *testing.T, y *ShardYerlesim, n uint64) {
	t.Helper()
	for id := uint64(1); id <= n; id++ {
		if err := y.Ekle(context.Background(), id, fmt.Sprintf("metin %d", id), nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGetirKopyaDegistirir(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	doldur(t, y, 1)
	k := y.katalog[1]
	getir := func(durum string) {
		t.Helper()
		if m, err := y.Getir(context.Background(), 1); err != nil || m != "metin 1" {
			t.Fatalf("%s: %q, %v", durum, m, err)
		}
	}
	getir("bütün düğümler sağlam")
	dugumler[k[0]].ayarla(0, errors.New("bozuk"))
	getir("ilk kopya hata veriyor")
	dugumler[k[0]].ayarla(time.Hour, nil)
	basla := time.Now()
	getir("ilk kopya donmuş")
	if s := time.Since(basla); s < 900*time.Millisecond || s > 1500*time.Millisecond {
		t.Fatalf("1 sn zaman aşımı bekleniyordu, %v sürdü", s)
	}
	y.kume.uyeler[k[0]].Canli = false // OLU olduğu bilinince beklenmemelidir
	basla = time.Now()
	getir("ilk kopya OLU")
	if s := time.Since(basla); s > 300*time.Millisecond {
		t.Fatalf("canlı kopya önce denenmedi: %v", s)
	}
}

func TestGetirHatalari(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	doldur(t, y, 1)
	dugumler[3].metin[99] = "artık" // düğümde var, katalogda yok
	if _, err := y.Getir(context.Background(), 99); !errors.Is(err, ErrBulunamadi) {
		t.Fatalf("ErrBulunamadi bekleniyordu: %v", err)
	}
	for _, d := range y.katalog[1] {
		dugumler[d].ayarla(0, errors.New("bozuk"))
	}
	if _, err := y.Getir(context.Background(), 1); !errors.Is(err, ErrErisilemez) {
		t.Fatalf("ErrErisilemez bekleniyordu: %v", err)
	}
}

func TestSorBirlestirir(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	doldur(t, y, 30)
	// Artıklar: katalogda olmayan id ve katalogdaki bir id'nin yanlış düğümdeki eski metni.
	for _, d := range dugumler {
		d.metin[0] = "artık" // skoru sonsuz: elenmezse ilk sırada çıkardı
		if !d.var_(1) {
			d.metin[1] = "eski metin"
		}
	}
	denetle := func(cevap int) {
		t.Helper()
		s, cevapVeren, sorgulanan, err := y.Sor(context.Background(), nil, 10)
		if err != nil || cevapVeren != cevap || sorgulanan != 5 || len(s) != 10 {
			t.Fatalf("%d sonuç, %d/%d, %v", len(s), cevapVeren, sorgulanan, err)
		}
		for i, x := range s {
			if x.ID != uint64(i+1) || x.Metin != fmt.Sprintf("metin %d", i+1) {
				t.Fatalf("%d. sonuç: %+v", i+1, x)
			}
		}
	}
	denetle(5)
	dugumler[2].ayarla(0, errors.New("bozuk")) // R-1 düğüm kaybı sonucu değiştirmemelidir
	denetle(4)
	dugumler[2].ayarla(0, nil)
	dugumler[4].ayarla(time.Hour, nil)
	basla := time.Now()
	denetle(4)
	if s := time.Since(basla); s < 1900*time.Millisecond || s > 2500*time.Millisecond {
		t.Fatalf("2 sn zaman aşımı bekleniyordu, %v sürdü", s)
	}
}

// Düğümler sırayla sorgulansaydı 5 × 300 ms sürerdi.
func TestSorParalel(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	doldur(t, y, 5)
	for _, d := range dugumler {
		d.ayarla(300*time.Millisecond, nil)
	}
	basla := time.Now()
	if _, n, _, _ := y.Sor(context.Background(), nil, 5); n != 5 {
		t.Fatalf("%d düğüm cevap verdi", n)
	}
	if s := time.Since(basla); s > 800*time.Millisecond {
		t.Fatalf("%v sürdü", s)
	}
}

// Kapalı ama henüz OLU sayılmamış bir düğüm: 6 saniyelik kalp atışı süresi dolmadan
// gelen ADD, GET ve ASK'lar da doğru çalışmalıdır.
func TestKapaliDugum(t *testing.T) {
	y, dugumler := testKumesi(t, 5)
	doldur(t, y, 20)
	dugumler[3].sunucu.Stop()
	for id := uint64(1); id <= 20; id++ {
		if m, err := y.Getir(context.Background(), id); err != nil || m != fmt.Sprintf("metin %d", id) {
			t.Fatalf("id %d: %q, %v", id, m, err)
		}
	}
	for id := uint64(21); id <= 40; id++ {
		if err := y.Ekle(context.Background(), id, "metin", nil); err != nil {
			t.Fatal(err)
		}
		kopyaDenetle(t, y, dugumler, id)
		if dugumler[3].var_(id) {
			t.Fatal("kapalı düğüme yazılmış görünüyor")
		}
	}
	s, cevapVeren, sorgulanan, err := y.Sor(context.Background(), nil, 40)
	if err != nil || len(s) != 40 || cevapVeren != 4 || sorgulanan != 5 {
		t.Fatalf("%d sonuç, %d/%d, %v", len(s), cevapVeren, sorgulanan, err)
	}
}

// Tek kalan kopya yeni açılan düğümdeyse Getir, gRPC bağlantısının yeniden
// kurulmasını beklemelidir.
func TestGetirYenidenBaslayanDugumuBekler(t *testing.T) {
	y, dugumler := testKumesi(t, 3)
	doldur(t, y, 1)
	k := y.katalog[1]
	dugumler[k[0]].sunucu.Stop()
	dugumler[k[1]].sunucu.Stop()
	if _, err := y.Getir(context.Background(), 1); !errors.Is(err, ErrErisilemez) {
		t.Fatalf("ErrErisilemez bekleniyordu: %v", err)
	}
	dugumler[k[1]].baslat(t)
	if m, err := y.Getir(context.Background(), 1); err != nil || m != "metin 1" {
		t.Fatalf("%q, %v", m, err)
	}
}

func TestSorCanliDugumler(t *testing.T) {
	y, _ := testKumesi(t, 3)
	doldur(t, y, 5)
	y.kume.uyeler[1].Canli = false // OLU düğüme sorulmamalıdır
	s, cevapVeren, sorgulanan, err := y.Sor(context.Background(), nil, 3)
	if err != nil || len(s) != 3 || cevapVeren != 2 || sorgulanan != 2 {
		t.Fatalf("%d sonuç, %d/%d, %v", len(s), cevapVeren, sorgulanan, err)
	}
	y.kume.uyeler[2].Canli, y.kume.uyeler[3].Canli = false, false
	s, cevapVeren, sorgulanan, err = y.Sor(context.Background(), nil, 3)
	if err != nil || len(s) != 0 || cevapVeren != 0 || sorgulanan != 0 {
		t.Fatalf("canlı düğüm yokken: %d sonuç, %d/%d, %v", len(s), cevapVeren, sorgulanan, err)
	}
}

// Ekle'nin OK dediği kayıt, koordinatör yeniden başladıktan sonra da okunabilmelidir.
func TestYenidenBaslayanKoordinator(t *testing.T) {
	y, _ := testKumesi(t, 5)
	doldur(t, y, 10)
	y2, err := YeniShardYerlesim(y.kume, 2, y.veri)
	if err != nil {
		t.Fatal(err)
	}
	defer y2.dosya.Close()
	for id := uint64(1); id <= 10; id++ {
		if m, err := y2.Getir(context.Background(), id); err != nil || m != fmt.Sprintf("metin %d", id) {
			t.Fatalf("id %d: %q, %v", id, m, err)
		}
	}
	if err := y2.Ekle(context.Background(), 10, "metin", nil); !errors.Is(err, ErrVar) {
		t.Fatalf("ErrVar bekleniyordu: %v", err)
	}
}

// Üç işlem aynı anda çalışırken: "go test -race" veri yarışlarını yakalamaktadır.
func TestEszamanliEkleGetirSor(t *testing.T) {
	y, _ := testKumesi(t, 5)
	const isci, kayit = 8, 25
	var wg sync.WaitGroup
	for w := range isci {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range kayit {
				id := uint64(w*kayit + i + 1)
				metin := fmt.Sprintf("metin %d", id)
				if err := y.Ekle(context.Background(), id, metin, nil); err != nil {
					t.Errorf("Ekle %d: %v", id, err)
				}
				if m, err := y.Getir(context.Background(), id); err != nil || m != metin {
					t.Errorf("Getir %d: %q, %v", id, m, err)
				}
				s, cevapVeren, _, err := y.Sor(context.Background(), nil, 10)
				if err != nil || cevapVeren != 5 {
					t.Errorf("Sor: %d düğüm, %v", cevapVeren, err)
				}
				gorulen := map[uint64]bool{}
				for _, x := range s {
					if gorulen[x.ID] {
						t.Errorf("id %d iki kez döndü", x.ID)
					}
					gorulen[x.ID] = true
				}
			}
		}()
	}
	wg.Wait()
	if y.Toplam() != isci*kayit {
		t.Fatalf("katalogda %d kayıt var", y.Toplam())
	}
}

// Çağıran vazgeçerse ya da erken hata dönülürse yavaş düğüm beklenmemeli ve
// geride çalışan goroutine kalmamalıdır.
func TestErkenDonusteSizintiYok(t *testing.T) {
	y, dugumler := testKumesi(t, 3)
	doldur(t, y, 5) // bütün bağlantılar kurulsun
	y.Sor(context.Background(), nil, 5)
	time.Sleep(100 * time.Millisecond)
	once := runtime.NumGoroutine()

	for _, d := range dugumler {
		d.ayarla(time.Hour, nil)
	}
	basla := time.Now()
	for i := range 20 {
		ctx, iptal := context.WithTimeout(context.Background(), 20*time.Millisecond)
		if err := y.Ekle(ctx, uint64(100+i), "metin", nil); !errors.Is(err, ErrYetersizKopya) {
			t.Fatalf("ErrYetersizKopya bekleniyordu: %v", err)
		}
		y.Getir(ctx, 1)
		y.Sor(ctx, nil, 5)
		iptal()
	}
	// Bir düğüm yavaş, ikisi hatalı: yavaş olan beklenmeden hata dönülmelidir.
	a := Adaylar(200, y.kume.Uyeler())
	for _, u := range a[1:] {
		dugumler[u.ID].ayarla(0, errors.New("bozuk"))
	}
	if err := y.Ekle(context.Background(), 200, "metin", nil); !errors.Is(err, ErrYetersizKopya) {
		t.Fatalf("ErrYetersizKopya bekleniyordu: %v", err)
	}
	if s := time.Since(basla); s > 2*time.Second {
		t.Fatalf("iptal edilen istekler beklendi: %v", s)
	}
	for range 50 {
		if runtime.NumGoroutine() <= once {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine sızıntısı: önce %d, sonra %d", once, runtime.NumGoroutine())
}
