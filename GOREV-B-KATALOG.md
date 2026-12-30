# Görev B – Katalog, koordinatör kurtarma ve çökme testi (Arda)

## Katalog biçimi

`katalog.log` yalnızca sona eklenir. Her kayıt bir satırdır: `<id> <düğüm,düğüm> <crc32>`

- CRC, satırın kendinden önceki kısmı içindir; yarım ya da bozuk satırı ayırt eder.
- Düğüm listesi, kaydın **gerçekten** yazıldığı düğümlerdir. Üye listesi değişince shard sırası da değişebildiği için GET haritaya değil kataloga bakar.
- Metin ve vektör tutulmaz; onlar yalnızca düğümlerdedir.

## Yazma sırası

1. `R` düğümden onay gelir.
2. Satır `katalog.log` sonuna yazılır, `fsync` yapılır.
3. Bellekteki katalog güncellenir, istemciye `OK` döner.

2. adımdan önce çökülürse kayıt düğümlerde kalabilir ama katalogda yoktur, hiçbir cevapta görünmez. İstemci de `OK` almamıştır.

`fsync` hata verirse dosyanın sonuna güvenilemez; koordinatör yeniden başlatılana kadar yeni ADD kabul edilmez.

## Eşzamanlı ADD

Id, tek kilit altında hem katalogda hem `bekleyen` kümesinde aranır ve hemen işaretlenir. Aynı id'li ikinci istek `ERROR VAR` alır. Kilit, ağ ve disk beklenirken tutulmaz.

## Koordinatör kurtarma

Açılışta dosya baştan okunur. Çökme yalnızca son satırı yarım bırakabilir, o satır `ftruncate` ile kesilir. Ortadaki bir satır bozuksa açılış hata verir; kesmek `OK` almış sonraki kayıtları silerdi. Shard haritası üye listesinden (`uyeler.txt`) yeniden hesaplanır.

## Bilinen sınır

Yarıda kalan bir ADD (`YETERSIZ_KOPYA`) metni bir düğümde bırakabilir. Aynı id sonra **farklı** metinle eklenirse o düğüm eski metni korur ve kopyalar farklılaşır.

## Test sonuçları (`bash scripts/cokme-testi.sh`)

29 Aralık 2026, Docker Desktop (Windows), 5 düğüm, R=2, `sahte-embedder`, N=10.000.

| Test | `DEPO=bellek` | `DEPO=disk` |
|---|---|---|
| T2: düğüm `kill -9`, 10.000 GET + 20 ASK | GECTI | DOLDURULACAK (`Ara` birleştirildikten sonraki sonuç) |
| T4: 5.000 ADD, yük altında koordinatör `kill -9` | GECTI | GECTI |
| T3: yük altında düğüm `kill -9` ve yeniden başlatma | Uygulanmaz (disk gerekir) | GECTI |

## M3 – Bir düğümün sistem çağrıları

Komut: `bash scripts/m3-olcum.sh`. Bir düğüm 1.000 `Kaydet` ve 100 `Ara` işlerken `strace -c -f`, 3 tekrar.
Küme 2 düğümlüdür; R=2 olduğu için ölçülen düğüm bütün kayıtları görür.

Makine: Intel Core i5-10210U, 8 mantıksal çekirdek, WSL2'ye ayrılan bellek 3,9 GB, Linux 6.6.87.2 (WSL2), Docker Desktop (Windows).

| Sistem çağrısı | Tekrar 1 | Tekrar 2 | Tekrar 3 | Ortalama | Neden |
|---|---:|---:|---:|---:|---|
| `pwrite64` | 2000 | 2000 | 2000 | 2000 | Kaydet başına 2: `metin.dat` ve `vektor.dat` |
| `fsync` | 2000 | 2000 | 2000 | 2000 | Kaydet başına 2: her yazmanın ardından bir |
| `pread64` | 12021 | 12021 | 12026 | 12023 | Ara başına 60 metin × 2 okuma (başlık, metin) = 12.000 |
| `fstat` | 8000 | 8000 | 8000 | 8000 | Kaydet'te 2 × 1.000 (dosya sonu) + okunan 6.000 metnin her biri için 1 |
| `write` | 3322 | 3305 | 3313 | 3313 | gRPC cevapları ve kalp atışları (ağ soketi) |
| `read` | 6633 | 6612 | 6626 | 6624 | gRPC istekleri; yaklaşık yarısı "veri yok" (EAGAIN) ile döner |
| `epoll_pwait` | 8056 | 8037 | 8049 | 8047 | Go çalışma zamanı soketlerde veri bekler |
| `futex` | 14293 | 13957 | 14742 | 14331 | Go thread'lerinin uyuması ve uyandırılması |
| `nanosleep` | 36905 | 37936 | 39976 | 38272 | Go zamanlayıcısının kısa beklemeleri |

### Yorum

- **Kaydet:** Tam 2 `pwrite64` ve 2 `fsync` vardır; `OK` sözünün maliyeti budur. Bir `fsync` ortalama 1,33 ms, bir `pwrite64` ortalama 0,19 ms sürmüştür.
- **Ara:** Vektörler `mmap` ile okunduğu için tarama sırasında `read` ya da `pread64` yapılmaz. `pread64` çağrıları yalnızca bulunan metinleri okur.
- **Neden 60 metin?** `ASK 10` için koordinatör her düğümden 10 + 50 sonuç ister (`araPayi`), çünkü katalogda olmayan kayıtlar elenecektir. Bedeli, istenen 10 yerine 60 metnin okunmasıdır.
- **Süreler:** `futex`, `epoll_pwait` ve `nanosleep` süreleri iş değil beklemedir ve bütün thread'lerin toplamıdır; bu yüzden toplam, gerçek süreden uzundur.
- `strace` her çağrıyı durdurduğu için düğümü yavaşlatır. Bu ölçümdeki hız (ortalama 65,6 ADD/sn) sistemin gerçek hızı değildir.
