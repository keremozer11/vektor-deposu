// t5 — Görev A, Üye 2: T5 testi ve M1 ölçümü.
//
//	t5 uret -n 1000000 -klasor /veri/t5     metin.dat + vektor.dat üretir (~1,5 GB)
//	t5 ara  -klasor /veri/t5 -yontem mmap   DiskDepo.Ara ile ASK 10 süresi (T5, M1)
//	t5 ara  -klasor /veri/t5 -yontem read   bütün vektor.dat'ı read ile okuyup aynı tarama (M1)
//
// uret, dosyaları ödevdeki biçimde DOĞRUDAN yazar (sonda tek fsync). 1.000.000
// kaydı Kaydet ile tek tek eklemek her kayıtta iki fsync demektir ve saatler
// sürer; ödev metni (bölüm 7) yükleme yöntemini serbest bırakmaktadır. ara -yontem
// mmap ise dosyaları AcDiskDepo ile açar; yani 1.000.000 kaydın kurtarma taraması
// (CRC doğrulama) da bu sırada çalışmış olur.
//
// Soğuk önbellek için önce: onbellek bosalt <klasor>/vektor.dat
package main

import (
	"bufio"           // Writer
	"encoding/binary" // LittleEndian
	"flag"
	"fmt"
	"hash/crc32" // ChecksumIEEE
	"io"         // ReadFull
	"log"
	"math"      // Sqrt
	"math/rand" // New, NewSource: tohumlu, her seferinde aynı vektörler
	"os"
	"path/filepath"
	"sort"
	"syscall" // Getrusage
	"time"

	"vektordeposu/dugum"
	"vektordeposu/vektor"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "kullanım: t5 uret|ara [seçenekler]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "uret":
		uret(os.Args[2:])
	case "ara":
		ara(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "kullanım: t5 uret|ara [seçenekler]")
		os.Exit(2)
	}
}

// rastgeleBirim, tohumlu üreteçten birim uzunlukta bir vektör üretir.
func rastgeleBirim(r *rand.Rand) []float32 {
	v := make([]float32, vektor.Boyut)
	var t float64
	for i := range v {
		x := r.NormFloat64()
		v[i] = float32(x)
		t += x * x
	}
	n := float32(1 / math.Sqrt(t))
	for i := range v {
		v[i] *= n
	}
	return v
}

func uret(args []string) {
	fs := flag.NewFlagSet("uret", flag.ExitOnError)
	n := fs.Int("n", 1_000_000, "kayıt sayısı")
	klasor := fs.String("klasor", "veri/t5", "çıktı klasörü")
	tohum := fs.Int64("tohum", 1, "rastgele tohum")
	fs.Parse(args)

	if err := os.MkdirAll(*klasor, 0o755); err != nil {
		log.Fatal(err)
	}
	mf, err := os.OpenFile(filepath.Join(*klasor, "metin.dat"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		log.Fatal(err)
	}
	vf, err := os.OpenFile(filepath.Join(*klasor, "vektor.dat"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		log.Fatal(err)
	}
	mw, vw := bufio.NewWriterSize(mf, 1<<20), bufio.NewWriterSize(vf, 1<<20)

	r := rand.New(rand.NewSource(*tohum))
	basla := time.Now()
	baslik := make([]byte, 16)
	for id := 1; id <= *n; id++ {
		metin := fmt.Sprintf("T5 kaydı %d", id)
		binary.LittleEndian.PutUint64(baslik[0:], uint64(id))
		binary.LittleEndian.PutUint32(baslik[8:], uint32(len(metin)))
		binary.LittleEndian.PutUint32(baslik[12:], crc32.ChecksumIEEE([]byte(metin)))
		mw.Write(baslik)
		mw.WriteString(metin)

		vw.Write(baslik[:8]) // id
		vw.Write(vektor.Kodla(rastgeleBirim(r)))
	}
	for _, w := range []*bufio.Writer{mw, vw} {
		if err := w.Flush(); err != nil {
			log.Fatal(err)
		}
	}
	mf.Sync() // → fsync
	vf.Sync()
	mf.Close()
	vf.Close()
	fmt.Printf("%d kayıt yazıldı (%s), %.1f sn\n", *n, *klasor, time.Since(basla).Seconds())
}

func ara(args []string) {
	fs := flag.NewFlagSet("ara", flag.ExitOnError)
	klasor := fs.String("klasor", "veri/t5", "dosyaların klasörü")
	yontem := fs.String("yontem", "mmap", "mmap | read")
	k := fs.Int("k", 10, "en yakın kaç kayıt")
	tekrar := fs.Int("tekrar", 5, "kaç sorgu")
	fs.Parse(args)

	// Sorgular da tohumludur: her çalıştırmada ve her yöntemde aynı sorgular.
	r := rand.New(rand.NewSource(42))
	sorgular := make([][]float32, *tekrar)
	for i := range sorgular {
		sorgular[i] = rastgeleBirim(r)
	}

	var aramaFn func(q []float32) []vektor.Sonuc
	switch *yontem {
	case "mmap":
		t := time.Now()
		d, err := dugum.AcDiskDepo(*klasor)
		if err != nil {
			log.Fatal(err)
		}
		defer d.Kapat()
		fmt.Printf("AcDiskDepo (kurtarma taraması + mmap): %.2f sn, %d kayıt\n", time.Since(t).Seconds(), d.Sayi())
		aramaFn = func(q []float32) []vektor.Sonuc {
			s, err := d.Ara(q, *k)
			if err != nil {
				log.Fatal(err)
			}
			return s
		}
	case "read":
		yol := filepath.Join(*klasor, "vektor.dat")
		aramaFn = func(q []float32) []vektor.Sonuc {
			f, err := os.Open(yol)
			if err != nil {
				log.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			b := make([]byte, st.Size())
			if _, err := io.ReadFull(f, b); err != nil { // → read × n: çekirdekten kullanıcı belleğine kopya
				log.Fatal(err)
			}
			return dugum.EnBenzerleriBul(b, len(b)/dugum.KayitBoyu, q, *k)
		}
	default:
		log.Fatal("yontem mmap ya da read olmalı")
	}

	var sureler []float64
	for i, q := range sorgular {
		var once, sonra syscall.Rusage
		syscall.Getrusage(syscall.RUSAGE_SELF, &once) // → getrusage
		t := time.Now()
		s := aramaFn(q)
		sure := time.Since(t).Seconds()
		syscall.Getrusage(syscall.RUSAGE_SELF, &sonra)
		sureler = append(sureler, sure)
		ilk := ""
		if len(s) > 0 {
			ilk = fmt.Sprintf("ilk: %d %.4f", s[0].ID, s[0].Skor)
		}
		fmt.Printf("%s sorgu %d: %.3f sn  minor fault %d  major fault %d  %s\n",
			*yontem, i+1, sure, sonra.Minflt-once.Minflt, sonra.Majflt-once.Majflt, ilk)
	}
	sort.Float64s(sureler)
	var top float64
	for _, x := range sureler {
		top += x
	}
	fmt.Printf("%s: ortalama %.3f sn, en kısa %.3f, en uzun %.3f (%d sorgu)\n",
		*yontem, top/float64(len(sureler)), sureler[0], sureler[len(sureler)-1], len(sureler))
}
