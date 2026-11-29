# qrisgomerch

![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)
[![Go Reference](https://pkg.go.dev/badge/github.com/Zakkurozu/qrisgomerch.svg)](https://pkg.go.dev/github.com/Zakkurozu/qrisgomerch)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Library Go dan CLI untuk mengakses data GoPay Merchant, mulai dari autentikasi OTP, pengelolaan sesi, hingga pembacaan QRIS dan riwayat transaksi.

Dibangun sebagai library Go mandiri yang dapat diintegrasikan langsung ke aplikasi Anda, dengan dukungan CLI untuk penggunaan melalui terminal.

> **Catatan:** qrisgomerch merupakan proyek independen dan tidak berafiliasi dengan GoPay, GoBiz, maupun GoTo. Library ini menggunakan API tidak resmi yang dapat berubah atau berhenti berfungsi sewaktu-waktu tanpa pemberitahuan.
> Penggunaan library ini sepenuhnya menjadi tanggung jawab pengguna. Pengembang dan kontributor tidak bertanggung jawab atas pembatasan akses, pemblokiran akun, kehilangan data, kerugian finansial, maupun konsekuensi lainnya yang timbul akibat penggunaan library ini.
> Gunakan secara bijak dan bertanggung jawab. Use at your own risk.

## Fitur

- Autentikasi OTP dan refresh token otomatis (satu kali pada HTTP 401/403).
- Discovery merchant dan pembacaan detail outlet.
- Pembacaan dan validasi payload QRIS statis.
- Riwayat transaksi QRIS/IDR dengan pagination dan normalisasi data.
- Penyimpanan sesi berbasis JSON atau custom `SessionStore`.
- CLI dan server HTTP lokal opsional.

## Persyaratan

- Go 1.26.0 atau lebih baru.
- macOS atau Linux (file locking menggunakan `flock`).
- Akun GoPay Merchant dengan akses OTP untuk penggunaan nyata.

## Instalasi CLI

```bash
git clone https://github.com/Zakkurozu/qrisgomerch.git
cd qrisgomerch
go build -o bin/qrisgomerch ./cmd/qrisgomerch
```

## Quick Start

```bash
./bin/qrisgomerch login
./bin/qrisgomerch merchants
```

Masukkan nomor HP merchant (`08...` atau `+628...`) dan kode OTP. Gunakan ID merchant dari output perintah `merchants` untuk membaca detail, QRIS, dan transaksi:

```bash
./bin/qrisgomerch detail --merchant-id MERCHANT_ID
./bin/qrisgomerch qris --merchant-id MERCHANT_ID
./bin/qrisgomerch transactions --merchant-id MERCHANT_ID
```

Sesi disimpan di `.gopay-session.json` secara default. Untuk menggunakan library secara langsung, ikuti contoh berikut.

## Penggunaan sebagai library

Tambahkan module ke project Go Anda (setelah tag `v0.1.0` tersedia):

```bash
go get github.com/Zakkurozu/qrisgomerch@v0.1.0
```

Package publik: `github.com/Zakkurozu/qrisgomerch/gopay` dan `github.com/Zakkurozu/qrisgomerch/qris`.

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

Jalankan `go mod tidy` setelah menambahkan import. Method lain yang tersedia: `Discover`, `Detail`, dan `QRIS`. `Page` membaca analytics mentah per halaman; gunakan `Transactions` untuk traversal dan validasi lengkap.

### Login dua tahap

1. Buat client dengan `gopay.NewClient(gopay.Options{Timeout: 30 * time.Second})`.
2. Panggil `RequestOTP(ctx, phone, "62")`; simpan challenge di sisi server.
3. Setelah OTP diterima, panggil `LoginOTP(ctx, otp, challenge.Token)`.
4. Simpan sesi, misalnya melalui `gopay.PrivateJSON(path, session)`.

Untuk dua request HTTP terpisah, simpan `client.DeviceID()` bersama challenge. Gunakan `Options.DeviceID` yang sama ketika membuat client verifikasi. Lindungi challenge, batasi masa berlaku dan frekuensi permintaan OTP, serta jangan kirim token sesi ke browser. Pengendalian alur tersebut menjadi tugas aplikasi.

### Penyimpanan sesi sendiri

Implementasikan `gopay.SessionStore` untuk database atau penyimpanan lain:

```go
type SessionStore interface {
    Load(context.Context) (gopay.Session, int64, error)
    CompareAndSwap(context.Context, int64, gopay.Session) (int64, error)
}
```

Buka client melalui `gopay.OpenStoredClient(ctx, store, options)`. Store harus menolak versi penulisan lama secara atomik. Aplikasi juga wajib mengunci seluruh operasi load/request/refresh lintas client atau proses yang berbagi sesi. Pemeriksaan versi saja tidak mencegah pengiriman refresh token yang sama dua kali. Enkripsi dan kontrol akses ditangani implementasi store, bukan library.

## Referensi CLI

### QRIS dan riwayat transaksi

Bila ada beberapa QRIS berbeda, pilih outlet:

```bash
./bin/qrisgomerch qris --merchant-id MERCHANT_ID --outlet-id OUTLET_ID
```

`qris` mencetak payload QRIS; `detail` dapat memuat profil dan payload QRIS. Token autentikasi tidak dicetak CLI.

Transaksi default mencakup 24 jam terakhir. Rentang eksplisit menggunakan RFC3339 dengan zona waktu, maksimal 720 jam:

```bash
./bin/qrisgomerch transactions --merchant-id MERCHANT_ID --from '2026-11-28T00:00:00+07:00' --to '2026-11-29T00:00:00+07:00'
```

### Bentuk transaksi

`Transactions` mengembalikan `[]gopay.Transaction`:

| **Field Go / JSON**          | **Arti**                                                         |
| ---------------------------- | ---------------------------------------------------------------- |
| `ID` / `id`                  | ID transaksi provider                                            |
| `AccountID` / `account_id`   | ID merchant provider                                             |
| `Amount` / `amount`          | Nominal integer dalam **rupiah**, bukan sen                      |
| `Currency` / `currency`      | `IDR`                                                            |
| `Status` / `status`          | `settled`, `pending`, `failed`, `refunded`, `partially_refunded` |
| `OccurredAt` / `occurred_at` | Waktu transaksi                                                  |
| `Reference` / `reference`    | Referensi provider bila tersedia                                 |

Library sudah mengonversi nominal feed provider: **jangan membagi `Amount` dengan 100 lagi**. Data yang tidak valid menghasilkan error. Bila kelengkapan feed tidak bisa dipastikan, operasi gagal alih-alih menyajikan hasil parsial sebagai lengkap.

Data transaksi provider bukan keputusan pelunasan invoice. Aturan pencocokan, pemrosesan bisnis secara idempoten, dan penanganan refund ditentukan aplikasi Anda.

## Sesi dan beberapa akun

Sesi default: `.gopay-session.json`, relatif terhadap direktori saat CLI dijalankan. Untuk beberapa akun, gunakan file terpisah:

```bash
./bin/qrisgomerch login --session-file account-a.session.json
./bin/qrisgomerch login --session-file account-b.session.json
./bin/qrisgomerch merchants --session-file account-a.session.json
```

File JSON menyimpan token **tanpa enkripsi**. Penulisan atomik memakai izin `0600`. Jangan memasukkan sesi, OTP, atau token ke repository, log, maupun issue GitHub.

`OpenClient` mengunci file sampai `Close` dipanggil. Dua proses tidak bisa memakai file yang sama melalui mekanisme ini secara bersamaan. Refresh disimpan sebelum request diulang; sesi yang telah diganti dari luar tidak ditimpa refresh lama. Jika refresh ditolak, hentikan polling dan login ulang, bukan retry tanpa batas.

### Perilaku login OTP

Kode negara default `62`; gunakan `login --country-code` bila diperlukan. CLI meminta satu challenge tanpa retry otomatis. Respons sukses berarti provider menerima permintaan, bukan bukti SMS sampai. Panjang OTP mengikuti provider. OTP disembunyikan pada terminal interaktif. Enter kosong menghentikan login tanpa verifikasi atau menimpa sesi sebelumnya.

## Error dan konfigurasi

Gunakan `errors.As` untuk membaca `*gopay.Error`: field `Status`, `Code`, dan `RetryAfter`. Field terakhir menyampaikan jeda dari HTTP 429; library tidak menjadwalkan polling atau backoff. `gopay.StatusCode(err)` juga tersedia. Pesan error provider yang dikembalikan library tidak memuat body respons atau token.

`gopay.Options` mengatur HTTP client, timeout, host API, versi aplikasi, dan device ID. Timeout per request bawaan lima detik; gunakan context untuk batas keseluruhan operasi. Jika memberikan `Options.HTTP`, kebijakan timeout dan redirect mengikuti client Anda.

Override versi provider melalui `QRISMERCHANTID_GOPAY_APP_VERSION`. Nama environment ini masih mengikuti implementasi awal. Host bawaan tersedia di `gopay.APIBase` dan `gopay.AnalyticsBase`.

## Server HTTP opsional

```bash
export QRISMERCHANT_BRIDGE_TOKEN="$(openssl rand -hex 32)"
./bin/qrisgomerch serve --session-file account-a.session.json --merchant-id MERCHANT_ID
```

Server bind ke `127.0.0.1:8103`, dapat diubah dengan `--port`. Token sepanjang 32–512 karakter. Kedua endpoint membutuhkan `Authorization: Bearer <QRISMERCHANT_BRIDGE_TOKEN>`:

- `GET /health`: kesehatan proses, bukan bukti sesi masih diterima provider.
- `GET /transactions?account_id=...&from=...&to=...&cursor=...`: maksimal 100 transaksi per halaman, cursor bertanda tangan berlaku lima menit.

File sesi dikunci selama server berjalan. Hentikan server sebelum memakai sesi itu dari CLI lain. Server tidak diperlukan untuk penggunaan library.

## Pengujian

```bash
go test -race ./...
go vet ./...
```

Test memakai provider HTTP sintetis lokal, tanpa OTP atau pembayaran nyata. Cakupannya: login, refresh, konflik sesi, QRIS/transaksi, pagination, pembagian rentang, rate-limit header, dan HTTP lokal. Hasil test tidak menjamin seluruh kondisi provider nyata. Implementasi terkait telah dipakai dalam integrasi aplikasi; itu tidak menggantikan verifikasi versi mandiri di lingkungan Anda. Dukungan Windows belum tersedia.

## Status dan ruang lingkup

Target rilis awal: `v0.1.0`. Public API masih dapat berubah selama versi `0.x`; lihat catatan rilis GitHub untuk perubahan. Dukungan production bergantung pada kebutuhan dan hasil verifikasi aplikasi Anda.

qrisgomerch berfokus pada akses data merchant, bukan payment gateway. Library tidak menyediakan login password, ShopeePay, payout, jurnal, watcher pembayaran, invoice, checkout, pencocokan pembayaran, maupun webhook pelunasan. QRIS yang dikembalikan merupakan payload statis, bukan QRIS dinamis atau gambar QR.

## Lisensi

Project ini didistribusikan dengan [MIT License](https://github.com/Zakkurozu/qrisgomerch/blob/main/LICENSE).

## Melaporkan masalah

Sertakan versi/tag atau commit, versi Go, OS, langkah reproduksi, dan kode error. Samarkan data contoh. Jangan lampirkan sesi JSON, OTP, token, nomor HP lengkap, atau data transaksi pelanggan.
