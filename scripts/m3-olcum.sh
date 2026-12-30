#!/usr/bin/env bash
# M3: bir düğüm 1.000 Kaydet ve 100 Ara işlerken yaptığı sistem çağrılarını saymaktadır.
#
# Kullanım (repo klasöründe):   bash scripts/m3-olcum.sh
#
# Küme 2 düğümlüdür: R=2 olduğu için her kayıt iki düğüme de gitmekte, ölçülen düğüm
# 1.000 Kaydet'in tamamını görmektedir. 3 tekrar yapılmakta, ortalamalar basılmaktadır.
# Ayrı bir compose projesinde (m3-olcum) çalışmaktadır; asıl kümenin verisine dokunmamaktadır.
set -euo pipefail
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1 # Git Bash /tmp gibi yolları çevirmesin
export COMPOSE_PROJECT_NAME=m3-olcum DEPO=disk EMBEDDER=sahte-embedder DUGUM_SAYISI=2

grep -q '^YERLESIM=shard' kume.conf || { echo "HATA: kume.conf içinde YERLESIM=shard olmalıdır" >&2; exit 2; }

trap 'docker compose down -v >/dev/null 2>&1 || true' EXIT
docker compose down -v >/dev/null 2>&1 || true
echo "küme başlatılıyor (2 düğüm, disk)..."
docker compose up --build -d koordinator dugum || { echo "HATA: küme başlatılamadı (asıl küme açıksa: docker compose down)" >&2; exit 2; }

canli=0
for _ in $(seq 60); do
    canli=$({ printf 'STATS\nQUIT\n' | docker compose exec -T koordinator nc -N 127.0.0.1 7000 2>/dev/null || true; } | grep -c ' CANLI ' || true)
    [[ $canli == 2 ]] && break
    sleep 1
done
[[ $canli == 2 ]] || { echo "HATA: 2 düğüm CANLI olmadı" >&2; exit 2; }

for i in 1 2 3; do
    echo; echo "=== tekrar $i ==="
    bash scripts/strace-dugum.sh 1 sh -c "yuk ekle -n 1000 -es 1 -ilk ${i}000000 && yuk sor -n 100 -k 10" | tee "strace-dugum-m3-$i.txt"
    grep -q '^  OK  *1000$' "strace-dugum-m3-$i.txt" || { echo "HATA: 1000 ADD'nin hepsi OK almadı" >&2; exit 1; }
    grep -q 'cevap veren 2/2  *100$' "strace-dugum-m3-$i.txt" || { echo "HATA: 100 ASK'in hepsi 2/2 cevap almadı" >&2; exit 1; }
done

# strace -c satırı: % time, seconds, usecs/call, calls, [errors], syscall
echo; echo "=== 3 tekrarın ortalaması ==="
echo "| Sistem çağrısı | Çağrı sayısı | Süre (sn) |"
echo "|---|---:|---:|"
awk '$1 ~ /^[0-9.]+$/ && $4 ~ /^[0-9]+$/ && NF >= 5 && $NF != "total" { c[$NF] += $4; s[$NF] += $2 }
     END { for (x in c) printf "| %s | %.0f | %.3f |\n", x, c[x] / 3, s[x] / 3 }' strace-dugum-m3-[123].txt | sort -t'|' -k3,3nr
echo; echo "=== makine ==="
docker compose exec -T dugum sh -c 'grep -m1 "model name" /proc/cpuinfo; echo "çekirdek: $(nproc)"; grep MemTotal /proc/meminfo; uname -sr'
