#!/usr/bin/env bash
# Çökme testleri: T2, T3 ve T4. Her biri için GECTI ya da KALDI basmaktadır.
#
# Kullanım (repo klasöründe):
#   bash scripts/cokme-testi.sh            DEPO=disk: T2, T4, T3
#   bash scripts/cokme-testi.sh bellek     DEPO=bellek: T2, T4 (T3 disk gerektirir)
#
# Ayrı bir compose projesinde (cokme-testi) çalışmaktadır; asıl kümenizin verisine
# dokunmamaktadır. Aynı portları kullandığı için önce asıl kümeyi durdurunuz:
#   docker compose down
#
# Değişkenler: N=10000 (T2 ve T3 kayıt sayısı), KURBAN=3 (öldürülecek düğüm;
# verilmezse rastgele), KORU=1 (test bitince küme ve veriler silinmesin).
set -euo pipefail
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1 # Git Bash, /veri gibi yolları Windows yoluna çevirmesin

export DEPO=${1:-disk} EMBEDDER=sahte-embedder DUGUM_SAYISI=5
N=${N:-10000}
PROJE=cokme-testi
KURBAN=${KURBAN:-$((RANDOM % DUGUM_SAYISI + 1))}
G=$(mktemp -d)
kalan=0

dc() { docker compose -p "$PROJE" "$@"; }
gonder() { dc exec -T koordinator nc -N 127.0.0.1 7000; } # stdin: komutlar, stdout: cevaplar
oldur() { docker kill -s KILL "$PROJE-$1" >/dev/null; }
baslat() { docker start "$PROJE-$1" >/dev/null; }
bitir() { echo "HATA: $*" >&2; exit 2; }

temizle() {
    if [[ ${KORU:-} == 1 ]]; then
        echo "küme açık bırakıldı; silmek için: docker compose -p $PROJE down -v"
    else
        dc down -v >/dev/null 2>&1 || true
    fi
    rm -rf "$G"
}

satir() { awk 'END { print NR }' "$1"; } # satır sayısı

canli_sayisi() { { printf 'STATS\nQUIT\n' | gonder 2>/dev/null || true; } | grep -c ' CANLI ' || true; }

# canli_bekle <n>: CANLI düğüm sayısı tam n olana kadar (en çok 60 sn) beklemektedir.
canli_bekle() {
    for _ in $(seq 60); do
        [[ $(canli_sayisi) == "$1" ]] && return 0
        sleep 1
    done
    return 1
}

# metinler <ilk> <n>: "id metin" satırları üretmektedir; her metin id'sini içermektedir.
metinler() {
    awk -v a="$1" -v n="$2" 'BEGIN {
        o = split("çoban demirci tüccar kayıkçı elçi", O, " ")
        s = split("yüzük harita kılıç mektup kazan şal altın", S, " ")
        for (i = a; i < a + n; i++) printf "%d %d numaralı %s eski %s buldu\n", i, i, O[i % o + 1], S[i % s + 1] }'
}

# ekle <metin dosyası> <cevap dosyası>: hepsini tek bağlantıdan ADD ile göndermektedir.
ekle() { { sed 's/^/ADD /' "$1"; echo QUIT; } | gonder >"$2"; }

# ok_olanlar <metin dosyası> <cevap dosyası>: OK almış satırlar. Cevaplar komutlarla aynı sıradadır.
ok_olanlar() { awk 'NR == FNR { c[FNR] = $0; next } c[FNR] == "OK"' "$2" "$1"; }

# dogrula <metin dosyası>: her id'yi GET ile okuyup metni karşılaştırmakta, yanlış id'leri basmaktadır.
dogrula() {
    { awk '{ print "GET " $1 }' "$1"; echo QUIT; } | gonder >"$G/get" || true
    awk 'NR == FNR { c[FNR] = $0; next }
         { id = $1; m = substr($0, length(id) + 2); if (c[FNR] != "TEXT " m) print id }' "$G/get" "$1"
}

# sonuc <test adı> <hata>: hata boşsa GECTI.
sonuc() {
    if [[ -z $2 ]]; then echo "$1: GECTI"; else echo "$1: KALDI  ($2)"; kalan=1; fi
}

# ozet <yanlış id dosyası>: "3 id okunamadı: 1 2 3"
ozet() { [[ ! -s $1 ]] || echo "$(satir "$1") id okunamadı: $(head -5 "$1" | tr '\n' ' ')"; }

sorular() { # 20 sabit soru
    awk 'BEGIN {
        o = split("çoban demirci tüccar kayıkçı elçi", O, " ")
        s = split("yüzük harita kılıç mektup", S, " ")
        for (i = 1; i <= o; i++) for (j = 1; j <= s; j++) printf "ASK 10 eski %s bulan %s\n", S[j], O[i]
        print "QUIT" }'
}

t2() {
    local ad="T2 (dugum kapsayıcısı $KURBAN kill -9, $N GET + 20 ASK)" hata=""
    metinler 1 "$N" >"$G/t2"
    ekle "$G/t2" "$G/t2.cevap" || true
    ok_olanlar "$G/t2" "$G/t2.cevap" >"$G/t2.ok"
    if [[ $(satir "$G/t2.ok") != "$N" ]]; then
        sonuc "$ad" "yükleme: $(satir "$G/t2.ok")/$N OK; diğerleri: $(grep -vE '^(OK|BYE)$' "$G/t2.cevap" | sort | uniq -c | head -3 | xargs)"
        return
    fi
    sorular | gonder >"$G/ask.once" || true

    oldur "dugum-$KURBAN" # OLU sayılması beklenmeden, hemen sorgulanmaktadır
    dogrula "$G/t2" >"$G/yanlis"
    hata=$(ozet "$G/yanlis")
    sorular | gonder >"$G/ask.sonra" || true

    # Başlıktaki "5/5" doğal olarak "4/5" olmaktadır; yalnızca o alan atılmaktadır.
    for f in once sonra; do awk '/^RESULTS / { print $1, $2; next } { print }' "$G/ask.$f" >"$G/ask.$f.t"; done
    if [[ $(grep -c '^RESULTS 10 5/5$' "$G/ask.once") != 20 ]]; then
        hata+="${hata:+; }çökmeden önce ASK 10 tam sonuç vermiyor (DiskDepo.Ara yazıldı mı?)"
    elif ! cmp -s "$G/ask.once.t" "$G/ask.sonra.t"; then
        hata+="${hata:+; }ASK sonuçları çökmeden sonra değişti"
    fi
    sonuc "$ad" "$hata"
    baslat "dugum-$KURBAN"
    canli_bekle 5 || bitir "düğüm $KURBAN kümeye dönmedi"
}

# yuk_altinda <metin dosyası> <cevap dosyası>: arka planda ADD başlatıp en az 1000 OK
# gelene kadar beklemektedir. Yük o ana kadar bittiyse 1 döndürmektedir.
yuk_altinda() {
    : >"$2"
    ekle "$1" "$2" 2>/dev/null &
    yuk_pid=$!
    while kill -0 "$yuk_pid" 2>/dev/null; do
        (($(grep -c '^OK$' "$2") >= 1000)) && return 0
        sleep 0.1
    done
    return 1
}

t4() {
    local ad="T4 (5000 ADD + yük altında koordinatör kill -9)" hata=""
    metinler 3000001 5000 >"$G/t4"
    ekle "$G/t4" "$G/t4.cevap" || true
    ok_olanlar "$G/t4" "$G/t4.cevap" >"$G/t4.ok"
    [[ $(satir "$G/t4.ok") == 5000 ]] || hata="yükleme: $(satir "$G/t4.ok")/5000 OK"

    metinler 4000001 "$N" >"$G/t4b"
    yuk_altinda "$G/t4b" "$G/t4b.cevap" || hata+="${hata:+; }yük, öldürmeden önce bitti (N'yi büyütünüz)"
    oldur koordinator-1
    wait "$yuk_pid" || true
    baslat koordinator-1
    canli_bekle 5 || { sonuc "$ad" "koordinatör yeniden başlayınca 5 düğüm CANLI olmadı"; bitir "küme toparlanmadı"; }

    ok_olanlar "$G/t4b" "$G/t4b.cevap" >>"$G/t4.ok"
    dogrula "$G/t4.ok" >"$G/yanlis"
    [[ ! -s $G/yanlis ]] || hata+="${hata:+; }$(ozet "$G/yanlis")"
    metinler 5000001 500 >"$G/t4c"
    ekle "$G/t4c" "$G/t4c.cevap" || true
    [[ $(grep -c '^OK$' "$G/t4c.cevap") == 500 ]] || hata+="${hata:+; }yeni ADD'ler devam etmiyor"
    sonuc "$ad" "$hata"
}

t3() {
    local ad="T3 (yük altında dugum kapsayıcısı $KURBAN kill -9 ve yeniden başlatma)" hata="" i kimlik
    metinler 6000001 "$N" >"$G/t3"
    yuk_altinda "$G/t3" "$G/t3.cevap" || hata="yük, öldürmeden önce bitti (N'yi büyütünüz)"
    oldur "dugum-$KURBAN"
    # OLU sayılmadan dönerse ve IP'si değişirse koordinatör ona yeni kimlik verir (kume.go, UyeOl).
    canli_bekle 4 || hata+="${hata:+; }ölen düğüm OLU sayılmadı"
    kill -0 "$yuk_pid" 2>/dev/null || hata+="${hata:+; }yük, düğüm dönmeden bitti (N'yi büyütünüz)"
    baslat "dugum-$KURBAN"
    wait "$yuk_pid" || true
    canli_bekle 5 || { sonuc "$ad" "düğüm yeniden açılamadı"; return; }

    ok_olanlar "$G/t3" "$G/t3.cevap" >"$G/t3.ok"
    [[ -s $G/t3.ok ]] || hata+="${hata:+; }hiç OK alınmadı"
    dogrula "$G/t3.ok" >"$G/yanlis"
    [[ ! -s $G/yanlis ]] || hata+="${hata:+; }$(ozet "$G/yanlis")"

    # R=2 olduğu için bozuk açılan düğümü öteki kopya gizleyebilir. Diğer düğümler
    # öldürülmekte ve katalogda bu düğümde görünen her OK'li id yalnızca ondan okunmaktadır.
    for i in $(seq "$DUGUM_SAYISI"); do [[ $i == "$KURBAN" ]] || oldur "dugum-$i"; done
    if ! canli_bekle 1; then
        hata+="${hata:+; }tek başına bırakılan düğüm CANLI kalmadı"
    else
        kimlik=$(printf 'STATS\nQUIT\n' | gonder | awk '$4 == "CANLI" { print $2 }')
        dc exec -T koordinator cat /veri/katalog.log |
            awk -v d="$kimlik" 'index("," $2 ",", "," d ",") { print $1 }' >"$G/idler"
        awk 'NR == FNR { v[$1]; next } $1 in v' "$G/idler" "$G/t3.ok" >"$G/t3.dugum"
        [[ -s $G/t3.dugum ]] || hata+="${hata:+; }düğümde hiç T3 kaydı yok"
        dogrula "$G/t3.dugum" >"$G/yanlis"
        [[ ! -s $G/yanlis ]] || hata+="${hata:+; }kurtarılan düğümde $(ozet "$G/yanlis")"
    fi
    sonuc "$ad" "$hata"
}

[[ $DEPO == disk || $DEPO == bellek ]] || bitir "kullanım: cokme-testi.sh [disk|bellek]"
grep -q '^YERLESIM=shard' kume.conf || bitir "kume.conf içinde YERLESIM=shard olmalıdır"
grep -q '^KOPYA=2' kume.conf || bitir "kume.conf içinde KOPYA=2 olmalıdır"

trap temizle EXIT
echo "küme başlatılıyor (DEPO=$DEPO, $DUGUM_SAYISI düğüm)..."
dc down -v >/dev/null 2>&1 || true
dc up --build -d koordinator dugum >"$G/up" 2>&1 || { tail -5 "$G/up" >&2; bitir "küme başlatılamadı (asıl küme açıksa: docker compose down)"; }
canli_bekle 5 || bitir "5 düğüm CANLI olmadı"

t2
t4
if [[ $DEPO == disk ]]; then t3; else echo "T3: ATLANDI (DEPO=disk gerekir)"; fi
exit "$kalan"
