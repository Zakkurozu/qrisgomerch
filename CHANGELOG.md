# Changelog

## v0.1.0

Rilis awal library dan CLI GoPay Merchant tidak resmi.

- Login nomor HP dan OTP, pengelolaan sesi, serta refresh token.
- Discovery dan detail merchant/outlet, pembacaan serta validasi QRIS statis.
- Feed transaksi QRIS/IDR dengan normalisasi nominal rupiah, validasi pagination,
  dan pembagian rentang waktu.
- Penyimpanan sesi file atomik dan antarmuka SessionStore untuk aplikasi pemakai.
- CLI mandiri dan server HTTP lokal opsional dengan bearer token.
- Pengujian provider sintetis dan dokumentasi penggunaan.

API masih dapat berubah pada versi 0.x. Target runtime macOS/Linux.
