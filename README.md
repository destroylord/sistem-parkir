# Sistem Parkir, tahap pertama

Kode tahap pertama untuk pintu masuk dan pintu keluar: tiket QR dan bayar
tunai. Baca plat, RFID member, QRIS, dashboard lengkap dan pengelolaan
jarak jauh dibuat di tahap berikutnya.

Semua bisa dicoba di laptop tanpa perangkat keras asli. Palang, printer
tiket dan pemindai QR diganti versi simulasi yang dikendalikan dari panel
di browser.

## Isi folder

| Folder | Isi |
|---|---|
| `cmd/pintu` | Program untuk Orange Pi. Sama untuk semua pintu, perannya (masuk atau keluar) datang dari config server. |
| `cmd/server` | Program server pusat di VPS: hitung tarif, catat transaksi, kirim config, halaman status. |
| `internal/tarif` | Mesin tarif: per jam, progresif, flat, gratis, masa gratis, toleransi, batas harian, menginap, tiket hilang. |
| `internal/tiket` | Isi QR tiket yang ditandatangani (HMAC), supaya pintu keluar bisa memeriksa tiket walau internet putus. |
| `internal/pintu` | Pengendali pintu, database lokal (SQLite), antrean kirim, panel lokal. |
| `internal/server` | Logika server, database server (SQLite), API admin. |
| `internal/konfig` | Bentuk config pintu (dari server dan lokal di Orange Pi) dan pemeriksaannya. |
| `internal/setup` | Wizard setup pertama kali di browser (htmx). |
| `internal/perangkat` | Palang (relay GPIO), printer ESC/POS, pemindai, dan versi simulasinya. |
| `internal/e2e` | Tes ujung ke ujung: broker, server dan dua pintu berjalan bersama. |
| `contoh` | Contoh pengaturan untuk uji coba di laptop dan untuk Orange Pi. |

## Mencoba di laptop

Butuh Go 1.26 atau lebih baru (Go yang lebih lama akan mengunduh versi
yang dibutuhkan sendiri). Jalankan dari folder ini, di tiga terminal:

```
go run ./cmd/server -config contoh/server.json
```

```
go run ./cmd/pintu -config contoh/masuk-1.json
```

```
go run ./cmd/pintu -config contoh/keluar-1.json
```

Lalu buka di browser:

- Pintu masuk: http://localhost:8081
- Pintu keluar: http://localhost:8082
- Status server: http://localhost:8080 (nama pengguna `admin`, sandi `admin-uji-coba-GANTI`)

Server contoh menjalankan broker MQTT sendiri di port 1883, jadi tidak
perlu memasang Mosquitto untuk uji coba. Tarif dan dua pintu contoh
diisi dari `contoh/awal.json` saat database server masih kosong.

### Alur masuk

1. Di panel pintu masuk, tekan **Kendaraan datang**.
2. Tekan **Ambil tiket Mobil** atau **Ambil tiket Motor**. Tiket dicetak (simulasi: disimpan sebagai gambar di `data/tiket`) dan palang terbuka.
3. Tekan **Kendaraan lewat palang**. Palang menutup.

### Alur keluar

1. Di panel pintu keluar, tekan **Kendaraan datang**.
2. Klik tiket di daftar tiket untuk "memindainya", atau tempel isi QR.
3. Tarif tampil di layar pelanggan dan di bagian petugas. Jika masih masa gratis, palang langsung terbuka.
4. Petugas menekan **Tunai diterima, buka palang**, lalu **Kendaraan lewat palang**.
5. Untuk tiket hilang, petugas menekan **Tiket hilang Mobil** atau **Motor**.

Tiket yang sudah dipakai keluar akan ditolak jika dipindai lagi.

### Mencoba saat internet putus

Hentikan program server (Ctrl+C), lalu jalankan alur masuk dan keluar
seperti biasa. Pintu keluar menghitung tarif sendiri dari salinan tarif di
pintu, dan semua transaksi menunggu di antrean pintu (terlihat di panel).
Jalankan server lagi: dalam beberapa detik antrean terkirim dan transaksi
muncul di halaman status, tanpa dobel.

## Tes

```
go test ./...
```

Yang diuji:

- Perhitungan tarif: masa gratis, tepat satu jam, lewat satu menit, batas harian, menginap, toleransi, flat, gratis, tiket hilang.
- Tiket: tanda tangan, tiket palsu atau diubah ditolak, panjang QR.
- Pintu: alur masuk dan keluar saat offline, antrean tetap ada saat kirim gagal dan setelah pintu dinyalakan ulang, server diam lalu pintu menghitung sendiri, tarif versi lama tetap dipakai untuk tiket lama, printer rusak membuat palang tetap tertutup, aturan config.
- Wizard setup: wajib kode setup, kode diganti setelah 5 kali salah, form lintas situs ditolak, isian salah dan pin yang dipakai ditolak, config tersimpan dengan izin 0600, sandi dan kunci tidak pernah tampil, ubah config tanpa mengetik ulang sandi, sertifikat CA yang ditempel, wizard tertutup setelah selesai.
- Ujung ke ujung lewat MQTT: tarif dari server, tiket bekas ditolak, server mati, broker mati, lalu semua data tersinkron dan ringkasan harian cocok.

## Kirim perubahan ke Orange Pi dan VPS

Saat ngoding, cukup pakai `go run` di laptop seperti di atas, tanpa build.
Untuk mengirim hasilnya ke perangkat asli, pakai satu perintah:

```
./deploy.sh pintu orangepi@192.168.1.50
./deploy.sh server root@parkir.contoh-domain.id
```

Skrip ini build program di laptop (pintu untuk ARM 64 bit, server untuk
amd64), menyalinnya lewat SSH, memasangnya di `/usr/local/bin`, lalu
me-restart service-nya. Sandi SSH cukup diketik sekali per tujuan. Jika
masuk bukan sebagai root, skrip memakai `sudo` di tujuan.

- **Pertama kali:** service systemd ikut dipasang dan diaktifkan. Di
  Orange Pi, wizard setup langsung terbuka jika config belum ada. Di VPS,
  skrip membuat pengguna sistem `parkir` dan menaruh contoh config di
  `/etc/parkir/server.json.contoh`; salin ke `/etc/parkir/server.json`,
  isi sandi dan kunci, lalu jalankan `sudo systemctl restart parkir-server`.
  Panduan lengkap menyiapkan VPS ada di [docs/VPS.md](docs/VPS.md).
- **Config tidak pernah ditimpa.** Service yang sudah diubah di tujuan
  juga dibiarkan.
- **Beberapa pintu sekaligus:** tulis semua alamatnya,
  `./deploy.sh pintu orangepi@mall-a-masuk-1 orangepi@mall-a-keluar-1`.
- **Jika program baru gagal jalan,** skrip menampilkan log terakhir.
  Program sebelumnya tersimpan sebagai `/usr/local/bin/parkir-pintu.lama`
  (atau `parkir-server.lama`) untuk dikembalikan.
- `--arch arm` untuk board 32 bit, `--dry-run` untuk melihat perintahnya
  tanpa mengirim apa pun. Port SSH lain atau kunci khusus diatur di
  `~/.ssh/config`.

Butuh Go, `ssh` dan `scp` di laptop, dan systemd di tujuan (Orange Pi OS,
Debian 12 atau Ubuntu 24.04). Di Windows, jalankan dari WSL atau Git Bash.

## Memasang di Orange Pi

Cara menyambung pin GPIO, relay palang, sensor loop, tombol, printer,
pemindai, port jaringan dan kamera CCTV ada di
[docs/PEMASANGAN.md](docs/PEMASANGAN.md).

Buat program untuk Orange Pi (ARM 64 bit) dari laptop:

```
GOOS=linux GOARCH=arm64 go build -o parkir-pintu ./cmd/pintu
```

Salin `parkir-pintu` ke Orange Pi (misalnya ke `/usr/local/bin/`), lalu
jalankan satu perintah ini:

```
sudo /usr/local/bin/parkir-pintu -config /etc/parkir/pintu.json
```

Karena `/etc/parkir/pintu.json` belum ada, program langsung membuka
**wizard setup** di browser. Di layar (atau log) Orange Pi tampil alamat
dan kode setup, misalnya:

```
=== Setup pintu parkir ===
Buka salah satu alamat ini di browser (laptop/HP di jaringan yang sama):
  http://192.168.1.50:8081
Kode setup: 4821-0397
```

Buka alamat itu dari laptop atau HP yang tersambung ke jaringan yang sama,
masukkan kode setup, lalu isi:

- Nama lokasi dan nama pintu (sama dengan di server).
- Alamat server MQTT, nama akun dan sandi pintu, dan sertifikat CA untuk
  `tls://` (bisa berupa path berkas atau ditempel langsung). Tombol
  **Tes sambungan** mencoba masuk ke broker dengan akun itu.
- Kunci tiket: harus sama dengan `sites.<lokasi>.ticket_key` di server.
- Lokasi database dan alamat panel pintu.
- Mode perangkat: asli atau simulasi. Untuk perangkat asli: pin relay
  palang, sensor, tombol tiket, printer dan pemindai. Wizard menampilkan
  chip GPIO, port serial dan printer yang ditemukan di board, dan tombol
  per chip untuk melihat daftar line beserta yang sedang dipakai.

Peran pintu (masuk atau keluar), tarif dan tulisan layar tidak ditanyakan,
karena datang dari server.

Setelah **Simpan dan jalankan pintu**, wizard memeriksa semua isian
(termasuk pin yang tidak ada atau sedang dipakai), menyimpan config, lalu
pintu langsung berjalan tanpa perlu dijalankan ulang. Halaman wizard
ditutup dan panel pintu kembali ke alamat di config (bawaan
`127.0.0.1:8081`, hanya dari Orange Pi).

Supaya otomatis jalan setiap Orange Pi menyala, pasang
`contoh/systemd/parkir-pintu.service`:

```
sudo cp contoh/systemd/parkir-pintu.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now parkir-pintu
journalctl -u parkir-pintu -f    # alamat dan kode setup tampil di sini
```

Untuk mengubah config nanti, jalankan dengan `-setup`. Sandi dan kunci
yang tersimpan tidak ditampilkan di form; kosongkan isiannya jika tidak
diganti.

```
sudo systemctl stop parkir-pintu
sudo /usr/local/bin/parkir-pintu -config /etc/parkir/pintu.json -setup
```

Keamanan wizard:

- Wizard hanya terbuka saat config belum ada (atau dengan `-setup`). Saat
  itu ia mendengarkan di semua jaringan pada port 8081, karena Orange Pi
  biasanya dipasang tanpa layar. Gunakan `-setup-listen 127.0.0.1:8081`
  jika mengisi langsung dari Orange Pi.
- Tanpa kode setup, form tidak bisa dibuka. Setelah 5 kali kode salah,
  kode diganti dan kode baru tampil di layar/log.
- Wizard memakai HTTP biasa, jadi sandi yang diketik lewat jaringan
  lokal tidak dienkripsi. Isi wizard dari jaringan lokasi yang tepercaya.
- Config disimpan dengan izin `0600` (hanya root yang bisa membaca).
  Sandi pintu dan kunci tiket tidak pernah dikirim balik ke browser.
- htmx sudah ada di dalam program, jadi wizard tetap bisa dibuka walau
  Orange Pi belum tersambung ke internet.

Config juga masih bisa diisi manual seperti `contoh/orangepi-masuk.json`.
Kunci tiket juga bisa diisi lewat variabel `PARKIR_TICKET_KEY` (menimpa
isi berkas).

## Memasang server di VPS

Cara paling mudah: `./deploy.sh server root@ALAMAT-VPS` (lihat di atas).
Service-nya ada di `contoh/systemd/parkir-server.service` (berjalan
sebagai pengguna `parkir`, data di `/var/lib/parkir`) dan contoh config
untuk VPS di `contoh/server-vps.json`. Build manual:

```
GOOS=linux GOARCH=amd64 go build -o parkir-server ./cmd/server
```

Untuk lokasi asli, pakai Mosquitto dengan TLS dan akun per pintu (contoh
di `contoh/mosquitto`), lalu matikan `embedded_broker` di pengaturan
server. Langkah lengkapnya untuk Debian 13, dari sertifikat TLS, akun
pintu, `server.json`, sampai mendaftarkan pintu dan mengisi wizard, ada di
[docs/VPS.md](docs/VPS.md). Ganti `admin_token` (minimal 12 karakter, atau lewat
`PARKIR_ADMIN_TOKEN`) dan semua kunci contoh.

## Tarif

Tarif disimpan per profil. Setiap perubahan membuat versi baru, dan tiket
mencatat versi yang berlaku saat masuk, jadi kendaraan yang masuk sebelum
tarif naik tetap membayar tarif lama.

```json
{ "id": "mall-umum", "name": "Mall, umum", "rules": [
  { "user_type": "public", "vehicle_type": "car", "kind": "hourly",
    "grace_minutes": 15, "tolerance_minutes": 0,
    "first_hour": 5000, "next_hour": 4000,
    "daily_max": 50000, "lost_ticket_fee": 75000 },
  { "user_type": "public", "vehicle_type": "motorcycle", "kind": "progressive",
    "grace_minutes": 10, "daily_max": 20000, "lost_ticket_fee": 30000,
    "blocks": [ { "hours": 1, "per_hour": 3000 },
                { "hours": 2, "per_hour": 2000 },
                { "hours": 0, "per_hour": 1000 } ] }
] }
```

Jenis aturan (`kind`):

- `hourly`: `first_hour` untuk jam pertama, `next_hour` untuk setiap jam berikutnya.
- `progressive`: tarif per jam berubah per blok jam. Blok dengan `hours` 0 berlaku untuk sisa waktu.
- `flat`: `flat_amount` sekali bayar, dihitung per 24 jam.
- `free`: gratis sampai `free_minutes`, setelah itu `next_hour` per jam yang dimulai.

Pilihan lain: `grace_minutes` (keluar dalam waktu ini gratis, lewat dari
itu dihitung dari awal), `tolerance_minutes` (kelebihan menit sampai
batas ini tidak dihitung jam baru), `daily_max` (batas per 24 jam, juga
untuk kendaraan menginap), `lost_ticket_fee`.

Angka di `contoh/awal.json` hanya contoh untuk uji coba.

## API admin

Semua alamat memakai nama pengguna `admin` dan sandi `admin_token`.

```
# daftar pintu dan statusnya
curl -u admin:TOKEN http://localhost:8080/api/pintu

# ganti tarif (membuat versi baru dan mengirimnya ke pintu)
curl -u admin:TOKEN -X PUT http://localhost:8080/api/tarif -d @tarif.json

# atur pintu
curl -u admin:TOKEN -X PUT http://localhost:8080/api/pintu/mall-uji/keluar-1 -d '{
  "role": "exit", "vehicle_types": ["car","motorcycle"],
  "exit_methods": ["qr_ticket"], "payment_methods": ["cash"],
  "tariff_profile_id": "mall-umum",
  "display": {"site_name": "Mall Uji Coba", "welcome": "Terima kasih."}}'

# kendaraan yang masih di dalam, ringkasan hari ini, dan transaksi untuk Excel
curl -u admin:TOKEN "http://localhost:8080/api/sesi?status=open"
curl -u admin:TOKEN "http://localhost:8080/api/ringkasan?tanggal=2026-12-13"
curl -u admin:TOKEN -o transaksi.csv "http://localhost:8080/api/transaksi.csv?tanggal=2026-12-13"
```

Config yang tidak sah ditolak server sebelum dikirim. Pintu yang sedang
offline menerima config terbaru begitu tersambung. Config yang datang saat
ada kendaraan di pintu dipakai setelah transaksi itu selesai.

## Cara kerja saat internet putus

- Setiap transaksi disimpan dulu di database pintu, bersama pesan untuk server, dalam satu langkah. Pesan dihapus dari antrean hanya setelah broker menerimanya, dan server membuang pesan yang sama jika terkirim dua kali.
- Pintu hanya mengirim antrean saat server mengumumkan dirinya online, jadi data tidak hilang jika broker baru hidup lagi sebelum server.
- Di pintu keluar, pintu bertanya ke server dulu (tunggu paling lama 3 detik). Jika server tidak menjawab, pintu menghitung sendiri dan menandai transaksi "dihitung di pintu".
- Satu tiket bisa lolos dua kali hanya jika ada dua pintu keluar yang sama-sama offline. Server menandai kejadian itu di kolom "Perlu dicek".

## Belum termasuk

- Baca plat, RFID member, e-money, QRIS (sudah ada di bentuk config, tetapi ditolak dengan pesan "belum tersedia di versi ini").
- Dashboard lengkap dengan login per peran, shift petugas, laporan setoran.
- PostgreSQL di server (sekarang SQLite; semua akses database ada di `internal/server/store.go`).
- Pembaruan program dari jarak jauh.

## Yang perlu dicek di perangkat asli

- Printer ESC/POS dan relay GPIO sudah ditulis, tetapi belum dicoba di perangkat asli.
- Wizard setup: daftar chip GPIO, port serial dan printer belum dicoba di Orange Pi asli.
- Pemindai QR dianggap mode serial USB (`scanner_device`, misalnya `/dev/ttyACM0`). Pemindai mode keyboard belum didukung.
- Sensor lewat dianggap "sudah lewat" saat sinyalnya hilang lagi. Sesuaikan jika loop detector di lokasi bekerja lain.
- Tiket hilang tidak menutup sesi masuknya, karena tiketnya tidak diketahui. Sesi itu tetap terlihat di "Kendaraan di dalam" untuk dicek petugas.
