#!/usr/bin/env bash
# T1 (ödev metni, bölüm 7): R = 2, 5 düğüm, 10.000 ADD.
#
# Geçme koşulları:
#   - 10.000 ADD isteğinin hepsi OK almalıdır.
#   - Katalogda tam 10.000 kayıt, düğümlerde toplam tam 20.000 kopya bulunmalıdır.
#   - Her düğümdeki kayıt sayısı ortalamanın (4.000) 0,8 ile 1,2 katı arasında olmalıdır.
#
# BOŞ bir kümede çalıştırılmalıdır.
# Çıkış kodu: 0 GECTI, 1 KALDI, 2 küme T1'e uygun değil (hiçbir kayıt eklenmez).
#
# Kullanım:
#   docker compose exec koordinator bash /kod/scripts/t1-dagilim.sh [sunucu] [port]
set -euo pipefail
cd "$(dirname "$0")/.."

readonly KAYIT=10000 R=2 DUGUM=5
sunucu=${1:-127.0.0.1} port=${2:-7000}

stats() { bash scripts/sor.sh STATS "$sunucu" "$port"; }
uygun_degil() { echo "T1 başlatılmadı: $*" >&2; exit 2; }

# 1. Ön koşullar: R = 2, tam 5 düğüm (hepsi CANLI), boş küme.
# Koordinatör de önce KOPYA ortam değişkenine, sonra kume.conf'a bakmaktadır.
kopya=${KOPYA:-$(sed -n 's/^KOPYA=//p' kume.conf)}
[[ $kopya == "$R" ]] || uygun_degil "KOPYA=$kopya, $R olmalı (kume.conf)"

once=$(stats) || uygun_degil "koordinatöre ($sunucu:$port) ulaşılamadı"
read -r dugum canli toplam < <(awk '
    /^DUGUM/  { d++; if ($4 == "CANLI") c++ }
    /^TOPLAM/ { t = $2 }
    END       { print d + 0, c + 0, t + 0 }' <<<"$once")
[[ $dugum == "$DUGUM" && $canli == "$DUGUM" ]] ||
    uygun_degil "$dugum düğüm var, $canli tanesi CANLI; tam $DUGUM CANLI düğüm olmalı"
[[ $toplam == 0 ]] || uygun_degil "küme boş değil (TOPLAM $toplam). Önce: docker compose down -v"

# 2. 10.000 ADD. yuk, her cevabın kaç kez geldiğini "OK   10000" biçiminde basmaktadır.
yuk_cikti=$(yuk -adres "$sunucu:$port" ekle -n "$KAYIT" -es 8 -ilk 1)
echo "$yuk_cikti"
ok=$(awk '$1 == "OK" && NF == 2 { n = $2 } END { print n + 0 }' <<<"$yuk_cikti")

sleep 5 # STATS'taki sayılar kalp atışıyla (2 sn'de bir) güncellenmektedir
sonra=$(stats)

echo
echo "STATS çıktısı:"
echo "$sonra"
echo

# 3. Denetim.
awk -v n="$KAYIT" -v r="$R" -v beklenen="$DUGUM" -v ok="$ok" '
    function denetle(ad, gercek, olmali) {
        printf "- %s %d / %d (%s)\n", ad, gercek, olmali, gercek == olmali ? "uygun" : "HATALI"
        if (gercek != olmali) hata = 1
    }
    /^DUGUM/  { id[++d] = $2; sayi[d] = $5; kopya += $5; if ($4 == "CANLI") canli++ }
    /^TOPLAM/ { katalog = $2 }
    END {
        ort = n * r / beklenen
        printf "Ortalama = %d x %d / %d = %d, kabul edilen aralık = %d - %d\n\n",
               n, r, beklenen, ort, ort * 0.8, ort * 1.2
        print "| Düğüm | Kayıt | Ortalamaya oranı | Ölçüt |"
        print "|---|---|---|---|"
        for (i = 1; i <= d; i++) {
            uygun = sayi[i] >= ort * 0.8 && sayi[i] <= ort * 1.2
            if (!uygun) hata = 1
            printf "| dugum-%s | %d | %.3f | %s |\n", id[i], sayi[i], sayi[i] / ort, uygun ? "uygun" : "DIŞINDA"
        }
        print ""
        denetle("OK alan ADD:", ok, n)
        denetle("Katalogdaki kayıt:", katalog, n)
        denetle("Düğümlerdeki toplam kopya:", kopya, n * r)
        denetle("CANLI düğüm:", canli, beklenen)
        print "\nT1: " (hata ? "KALDI" : "GECTI")
        exit hata
    }' <<<"$sonra"
