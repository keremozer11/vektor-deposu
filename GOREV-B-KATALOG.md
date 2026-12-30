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

| Test | Sonuç |
|---|---|
| T2 | DOLDURULACAK |
| T3 | DOLDURULACAK |
| T4 | DOLDURULACAK |

## M3 – strace

DOLDURULACAK: makine bilgisi, komut, 3 tekrarın tablosu, yorum
