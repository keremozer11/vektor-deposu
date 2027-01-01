#!/usr/bin/env bash
# T1: N kayıt eklemekte ve kayıtların düğümlere dengeli dağıldığını denetlemektedir.
# Ölçüt (ödev metni, 6.1): her düğüm, ortalama = N × R / düğüm sayısı değerinin
# 0,8 ile 1,2 katı arasında olmalıdır. BOŞ bir kümede çalıştırılmalıdır.
#
# Kullanım:
#   docker compose exec koordinator bash /kod/scripts/t1-dagilim.sh [N] [sunucu] [port]
set -euo pipefail
cd "$(dirname "$0")/.."

n=${1:-10000} sunucu=${2:-127.0.0.1} port=${3:-7000}
r=${KOPYA:-$(sed -n 's/^KOPYA=//p' kume.conf)}
stats() { bash scripts/sor.sh STATS "$sunucu" "$port"; }

eski=$(stats | awk '/^TOPLAM/ {print $2}')
if [[ $eski != 0 ]]; then
    echo "küme boş değil (TOPLAM $eski). Önce: docker compose down -v" >&2
    exit 2
fi

yuk -adres "$sunucu:$port" ekle -n "$n" -es 8 -ilk 1
sleep 5 # STATS'taki sayılar kalp atışıyla (2 sn'de bir) güncellenmektedir

echo
stats | awk -v n="$n" -v r="$r" '
    /^DUGUM/  { id[++d] = $2; durum[d] = $4; sayi[d] = $5; toplam += $5 }
    /^TOPLAM/ { katalog = $2 }
    END {
        if (d == 0) { print "T1: KALDI (düğüm yok)"; exit 1 }
        if (d != 5) { print "T1: KALDI (5 düğüm gerekli)"; exit 1 }
        ort = n * r / d
        printf "R = %d, düğüm = %d, ortalama = %d x %d / %d = %.0f, sınır = %.0f - %.0f\n\n",
               r, d, n, r, d, ort, ort * 0.8, ort * 1.2
        print "| Düğüm | Kayıt | Ortalamaya oranı | Ölçüt |"
        print "|---|---|---|---|"
        for (i = 1; i <= d; i++) {
            uygun = durum[i] == "CANLI" && sayi[i] >= ort * 0.8 && sayi[i] <= ort * 1.2
            if (!uygun) hata = 1
            printf "| dugum-%s | %d | %.3f | %s |\n", id[i], sayi[i], sayi[i] / ort, uygun ? "uygun" : "DIŞINDA"
        }
        printf "\nKatalog: %d / %d kayıt. Düğümlerdeki toplam kopya: %d / %d\n", katalog, n, toplam, n * r
        if (katalog != n || toplam != n * r) hata = 1
        print "T1: " (hata ? "KALDI" : "GECTI")
        exit hata
    }'
