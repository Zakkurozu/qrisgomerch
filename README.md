# qrisgomerch

Library dan CLI Go tidak resmi untuk GoPay Merchant: login OTP, pengelolaan sesi,
merchant, QRIS statis, dan riwayat transaksi.

Project ini mandiri. Tidak membutuhkan Python, payment gateway, dashboard, atau
database tertentu. Gunakan sebagai library di aplikasi Go atau melalui CLI.

> Project independen, tidak berafiliasi dengan atau didukung oleh GoPay, GoBiz,
> maupun GoTo. Endpoint provider dapat berubah. Gunakan untuk akun dan data merchant
> yang memang boleh Anda akses.

## Status dan versi

Versi awal: **v0.1.0**. API library dapat berubah selama versi
`0.x`; perubahan dijelaskan pada catatan rilis GitHub. Project ini tidak menjanjikan kesiapan untuk seluruh
kebutuhan production.

Repository: [Zakkurozu/qrisgomerch](https://github.com/Zakkurozu/qrisgomerch).
Module Go: `github.com/Zakkurozu/qrisgomerch`.

## Fitur

| Fitur | Dukungan |
| --- | --- |
| Login OTP | Meminta challenge dan memverifikasi kode |
| Sesi | Access/refresh token; refresh otomatis satu kali pada HTTP 401/403 |
| Merchant | Discovery dan pembacaan detail/outlet |
| QRIS | Membaca QRIS statis dan memvalidasi payload |
| Transaksi | Feed QRIS/IDR, pemeriksaan pagination, normalisasi data |
| Penyimpanan | File JSON atau implementasi `SessionStore` milik aplikasi |
| CLI | Login, merchant, detail, QRIS, dan transaksi |
| HTTP opsional | Endpoint lokal baca transaksi dengan bearer token |

Tidak tersedia: login password, ShopeePay, payout, jurnal, watcher pembayaran,
invoice, checkout, pencocokan pembayaran, atau webhook pelunasan. Pembacaan QRIS
menghasilkan **payload statis**, bukan generator QRIS dinamis atau gambar QR.

## Persyaratan

- Go **1.26.0 atau lebih baru**, sesuai `go.mod`.
- macOS atau Linux; penguncian sesi memakai `flock`.
- Akun GoPay Merchant dan akses OTP untuk penggunaan nyata.

Pengujian otomatis tidak membutuhkan kredensial provider atau database.

## Mulai cepat

Clone repository, kemudian build CLI:

```sh
git clone https://github.com/Zakkurozu/qrisgomerch.git
cd qrisgomerch
```

Dari direktori root repository:

```sh
go build -o bin/qrisgomerch ./cmd/qrisgomerch
./bin/qrisgomerch login
./bin/qrisgomerch merchants
```

Masukkan nomor HP akun GoPay Merchant (`08...` atau `+628...`), kemudian OTP.
Kode negara default `62`; gunakan `login --country-code` bila diperlukan.
CLI meminta satu challenge tanpa retry otomatis. Respons sukses berarti provider
menerima permintaan, bukan bukti SMS sampai. Panjang OTP mengikuti provider.
OTP disembunyikan pada terminal interaktif. Enter kosong menghentikan login tanpa
verifikasi atau menimpa sesi sebelumnya.

## Merchant, QRIS, dan transaksi

Gunakan ID dari hasil `merchants`:

```sh
./bin/qrisgomerch detail --merchant-id MERCHANT_ID
./bin/qrisgomerch qris --merchant-id MERCHANT_ID
./bin/qrisgomerch transactions --merchant-id MERCHANT_ID
```

Bila ada beberapa QRIS berbeda, pilih outlet:

```sh
./bin/qrisgomerch qris --merchant-id MERCHANT_ID --outlet-id OUTLET_ID
```

`qris` mencetak payload QRIS; `detail` dapat memuat profil dan payload QRIS.
Token autentikasi tidak dicetak CLI.

Transaksi default mencakup 24 jam terakhir. Rentang eksplisit menggunakan RFC3339
dengan zona waktu, maksimal 720 jam:

```sh
./bin/qrisgomerch transactions --merchant-id MERCHANT_ID --from '2026-11-28T00:00:00+07:00' --to '2026-11-29T00:00:00+07:00'
```

### Bentuk transaksi

`Transactions` mengembalikan `[]gopay.Transaction`:

| Field Go / JSON | Arti |
| --- | --- |
| `ID` / `id` | ID transaksi provider |
| `AccountID` / `account_id` | ID merchant provider |
| `Amount` / `amount` | Nominal integer dalam **rupiah**, bukan sen |
| `Currency` / `currency` | `IDR` |
| `Status` / `status` | `settled`, `pending`, `failed`, `refunded`, `partially_refunded` |
| `OccurredAt` / `occurred_at` | Waktu transaksi |
| `Reference` / `reference` | Referensi provider bila tersedia |

Library sudah mengonversi nominal feed provider: **jangan membagi `Amount` dengan
100 lagi**. Data yang tidak valid menghasilkan error. Bila kelengkapan feed tidak
bisa dipastikan, operasi gagal alih-alih menyajikan hasil parsial sebagai lengkap.

Data transaksi provider bukan keputusan pelunasan invoice. Aturan pencocokan,
pemrosesan bisnis secara idempoten, dan penanganan refund ditentukan aplikasi Anda.

## Sesi dan beberapa akun

Sesi default: `.gopay-session.json`, relatif terhadap direktori saat CLI dijalankan.
Untuk beberapa akun, gunakan file terpisah:

```sh
./bin/qrisgomerch login --session-file account-a.session.json
./bin/qrisgomerch login --session-file account-b.session.json
./bin/qrisgomerch merchants --session-file account-a.session.json
```

File JSON menyimpan token **tanpa enkripsi**. Penulisan atomik memakai izin `0600`.
Jangan memasukkan sesi, OTP, atau token ke repository, log, maupun issue GitHub.

`OpenClient` mengunci file sampai `Close` dipanggil. Dua proses tidak bisa memakai
file yang sama melalui mekanisme ini secara bersamaan. Refresh disimpan sebelum
request diulang; sesi yang telah diganti dari luar tidak ditimpa refresh lama.
Jika refresh ditolak, hentikan polling dan login ulang, bukan retry tanpa batas.

## Menggunakan sebagai library

Dari project Go Anda:

```sh
go get github.com/Zakkurozu/qrisgomerch@v0.1.0
```

Package publik: `github.com/Zakkurozu/qrisgomerch/gopay` dan
`github.com/Zakkurozu/qrisgomerch/qris`.

Contoh membaca transaksi dari sesi yang sudah dibuat melalui CLI:

```go
package main

import (
    "context"
    "fmt"
    "log"
    "time"

    "github.com/Zakkurozu/qrisgomerch/gopay"
)

func main() {
    ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
    defer cancel()

    client, err := gopay.OpenClient("account-a.session.json", gopay.Options{})
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    to := time.Now().UTC()
    rows, err := client.Transactions(ctx, "MERCHANT_ID", to.Add(-24*time.Hour), to)
    if err != nil {
        log.Fatal(err)
    }
    for _, row := range rows {
        fmt.Printf("%s Rp%d %s\n", row.ID, row.Amount, row.Status)
    }
}
```

Jalankan `go mod tidy` setelah menambahkan import. Method lain yang tersedia:
`Discover`, `Detail`, dan `QRIS`. `Page` membaca analytics mentah per halaman;
gunakan `Transactions` untuk traversal dan validasi lengkap.

### Login dua tahap

1. Buat client dengan `gopay.NewClient(gopay.Options{Timeout: 30 * time.Second})`.
2. Panggil `RequestOTP(ctx, phone, "62")`; simpan challenge di sisi server.
3. Setelah OTP diterima, panggil `LoginOTP(ctx, otp, challenge.Token)`.
4. Simpan sesi, misalnya melalui `gopay.PrivateJSON(path, session)`.

Untuk dua request HTTP terpisah, simpan `client.DeviceID()` bersama challenge.
Gunakan `Options.DeviceID` yang sama ketika membuat client verifikasi.
Lindungi challenge, batasi masa berlaku dan frekuensi permintaan OTP, serta jangan
kirim token sesi ke browser. Pengendalian alur tersebut menjadi tugas aplikasi.

### Penyimpanan sesi sendiri

Implementasikan `gopay.SessionStore` untuk database atau penyimpanan lain:

```go
type SessionStore interface {
    Load(context.Context) (gopay.Session, int64, error)
    CompareAndSwap(context.Context, int64, gopay.Session) (int64, error)
}
```

Buka client melalui `gopay.OpenStoredClient(ctx, store, options)`. Store harus
menolak versi penulisan lama secara atomik. Aplikasi juga wajib mengunci seluruh
operasi load/request/refresh lintas client atau proses yang berbagi sesi.
Pemeriksaan versi saja tidak mencegah pengiriman refresh token yang sama dua kali.
Enkripsi dan kontrol akses ditangani implementasi store, bukan library.

## Error dan konfigurasi

Gunakan `errors.As` untuk membaca `*gopay.Error`: field `Status`, `Code`, dan
`RetryAfter`. Field terakhir menyampaikan jeda dari HTTP 429; library tidak
menjadwalkan polling atau backoff. `gopay.StatusCode(err)` juga tersedia.
Pesan error provider yang dikembalikan library tidak memuat body respons atau token.

`gopay.Options` mengatur HTTP client, timeout, host API, versi aplikasi, dan device ID.
Timeout per request bawaan lima detik; gunakan context untuk batas keseluruhan
operasi. Jika memberikan `Options.HTTP`, kebijakan timeout dan redirect mengikuti
client Anda.

Override versi provider melalui `QRISMERCHANTID_GOPAY_APP_VERSION`. Nama environment
ini masih mengikuti implementasi awal. Host bawaan tersedia di `gopay.APIBase` dan
`gopay.AnalyticsBase`.

## Server HTTP opsional

```sh
export QRISMERCHANT_BRIDGE_TOKEN="$(openssl rand -hex 32)"
./bin/qrisgomerch serve --session-file account-a.session.json --merchant-id MERCHANT_ID
```

Server bind ke `127.0.0.1:8103`, dapat diubah dengan `--port`. Token sepanjang
32–512 karakter. Kedua endpoint membutuhkan
`Authorization: Bearer <QRISMERCHANT_BRIDGE_TOKEN>`:

- `GET /health`: kesehatan proses, bukan bukti sesi masih diterima provider.
- `GET /transactions?account_id=...&from=...&to=...&cursor=...`: maksimal 100
  transaksi per halaman, cursor bertanda tangan berlaku lima menit.

File sesi dikunci selama server berjalan. Hentikan server sebelum memakai sesi
itu dari CLI lain. Server tidak diperlukan untuk penggunaan library.

## Pengujian dan batas verifikasi

```sh
go test -race ./...
go vet ./...
```

Test memakai provider HTTP sintetis lokal, tanpa OTP atau pembayaran nyata.
Cakupannya: login, refresh, konflik sesi, QRIS/transaksi, pagination, pembagian
rentang, rate-limit header, dan HTTP lokal. Hasil test tidak menjamin seluruh
kondisi provider nyata. Implementasi terkait telah dipakai dalam integrasi aplikasi;
itu tidak menggantikan verifikasi versi mandiri di lingkungan Anda.
Dukungan Windows belum tersedia.

## Referensi dan atribusi

Bagian GoPay dikembangkan dengan referensi implementasi Python
[QrisMerchantID oleh AlfinAI](https://github.com/AlfinAI/QrisMerchantID).
Ini bukan port lengkap; hanya fitur GoPay yang tercantum di atas yang disediakan.

## Lisensi

Project ini didistribusikan dengan [MIT License](LICENSE).
Referensi dan atribusi project asal dicantumkan di atas.

## Melaporkan masalah

Sertakan versi/tag atau commit, versi Go, OS, langkah reproduksi, dan kode error.
Samarkan data contoh. Jangan lampirkan sesi JSON, OTP, token, nomor HP lengkap,
atau data transaksi pelanggan.
