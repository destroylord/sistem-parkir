# Panduan pemasangan perangkat pintu parkir

Panduan ini menjelaskan cara memasang satu pintu parkir (masuk atau keluar)
yang memakai satu Orange Pi 4 Pro: pin GPIO, kabel relay palang, sensor
loop, tombol tiket, printer, pemindai QR, port jaringan, dan kamera CCTV.
Urutan kerja dan daftar tes ada di bagian akhir.

> **Status:** kode tahap 1 belum pernah diuji dengan Orange Pi, palang,
> printer dan pemindai asli. Semua langkah di sini perlu dicoba dulu di
> meja (bench test) sebelum dipasang di lokasi.

## Daftar isi

1. [Gambaran satu pintu](#1-gambaran-satu-pintu)
2. [Pin 40 kaki Orange Pi 4 Pro](#2-pin-40-kaki-orange-pi-4-pro)
3. [Mencari chip dan line GPIO di board](#3-mencari-chip-dan-line-gpio-di-board)
4. [Menyambung relay ke palang](#4-menyambung-relay-ke-palang)
5. [Menyambung sensor loop](#5-menyambung-sensor-loop)
6. [Menyambung tombol tiket](#6-menyambung-tombol-tiket)
7. [Printer tiket](#7-printer-tiket)
8. [Pemindai QR](#8-pemindai-qr)
9. [Listrik, ground dan panel box](#9-listrik-ground-dan-panel-box)
10. [Jaringan dan port](#10-jaringan-dan-port)
11. [Kamera CCTV](#11-kamera-cctv)
12. [Mengisi config pintu](#12-mengisi-config-pintu)
13. [Urutan pemasangan](#13-urutan-pemasangan)
14. [Daftar tes per perangkat](#14-daftar-tes-per-perangkat)
15. [Sumber dan yang belum dipastikan](#15-sumber-dan-yang-belum-dipastikan)

---

## 1. Gambaran satu pintu

```
                 Internet / VPN (Tailscale)
                          |
                 [Switch PoE di pintu]
                   |              |
           [Orange Pi 4 Pro]   [Kamera IP]   (kamera belum dipakai kode tahap 1)
            |    |     |
   USB -----+    |     +----- 40 pin GPIO
   |   |         |              |  |  |  |
Printer Pemindai HDMI       Relay Opto Tombol
 tiket    QR    (layar      |     |     |
               opsional)  Palang Loop  Tiket
                                detector
```

Yang dibaca dan dikendalikan program `parkir-pintu`:

| Sinyal | Arah | Isian config | Wajib? |
|---|---|---|---|
| Relay buka palang | keluar | `gate_open_pin` | ya (mode `real`) |
| Relay tutup palang | keluar | `gate_close_pin` | tidak, kosongkan jika palang menutup sendiri lewat loop-nya |
| Sensor kendaraan datang (loop A, sebelum palang) | masuk | `presence_pin` | wajib di pintu masuk (tanpa ini tombol tiket diabaikan), disarankan di pintu keluar |
| Sensor kendaraan lewat (loop B, di bawah atau sesudah palang) | masuk | `passed_pin` | sangat disarankan |
| Tombol tiket mobil | masuk | `button_pins.car` | pintu masuk |
| Tombol tiket motor | masuk | `button_pins.motorcycle` | pintu masuk jika ada motor |
| Printer tiket | USB | `printer_device` | pintu masuk |
| Pemindai QR | USB | `scanner_device` | pintu keluar |

Cara kerja singkat menurut kode:

- **Pintu masuk:** kendaraan berdiri di loop A, pengemudi menekan tombol,
  tiket QR dicetak, palang dibuka (relay buka diberi pulsa). Saat loop B
  kembali kosong (kendaraan sudah lewat), program menutup palang.
- **Pintu keluar:** kendaraan di loop A, tiket dipindai, tarif dihitung,
  palang dibuka setelah dibayar, lalu ditutup saat loop B kosong lagi.
- Relay hanya diberi **pulsa** (bawaan 500 ms), tidak ditahan menyala.

---

## 2. Pin 40 kaki Orange Pi 4 Pro

Yang sudah pasti dari sumber resmi Orange Pi:

- Ada **28 pin GPIO** di header 40 kaki, dan **semua bekerja di 3,3 V**.
  Jangan pernah memberi 5 V atau 12 V ke pin GPIO.
- **Pin fisik 7 adalah GPIO PL4** (nomor wPi 2).
- Perintah `gpio readall` (wiringOP, sudah terpasang di image Orange Pi)
  menampilkan tabel lengkap nama GPIO untuk setiap pin fisik.

Yang **belum** bisa saya pastikan dari teks resmi: nama GPIO untuk pin
lain. Tabel resmi hanya berupa gambar. Jumlah 28 GPIO cocok dengan tata
letak Raspberry Pi, jadi letak 3,3 V, 5 V dan GND di bawah mengikuti tata
letak itu. **Cocokkan dulu dengan tulisan di board dan `gpio readall`**
sebelum menyambung kabel.

### Pin yang disarankan

Pin dipilih yang biasanya GPIO biasa, dan menjauhi pin I2C (3, 5), UART
(8, 10), SPI (19, 21, 23, 24, 26) dan pin ID (27, 28).

| Pin fisik | Dipakai untuk | Isian config | Catatan |
|---|---|---|---|
| 1 | 3,3 V untuk sisi logika modul relay dan modul optocoupler | | arus kecil saja |
| 6 | GND bersama | | |
| 7 | Relay buka palang | `gate_open_pin` | GPIO PL4 (pasti) |
| 11 | Relay tutup palang (opsional) | `gate_close_pin` | cek nama di `gpio readall` |
| 13 | Sensor kendaraan datang (loop A) | `presence_pin` | cek nama di `gpio readall` |
| 15 | Sensor kendaraan lewat (loop B) | `passed_pin` | cek nama di `gpio readall` |
| 16 | Tombol tiket mobil | `button_pins.car` | cek nama di `gpio readall` |
| 18 | Tombol tiket motor | `button_pins.motorcycle` | cek nama di `gpio readall` |
| 9, 14, 20, 25 | GND tambahan untuk tombol dan sensor | | |
| 22, 29, 31 | Cadangan | | pakai jika salah satu pin di atas ternyata sudah dipakai sistem |

Tata letak header (dilihat dari atas, pin 1 bertanda segi empat atau
segitiga di board):

```
            3,3V  (1) (2)  5V
       I2C, jgn  (3) (4)  5V
       I2C, jgn  (5) (6)  GND  <- GND bersama
 RELAY BUKA PL4  (7) (8)  UART, jgn
            GND  (9) (10) UART, jgn
   RELAY TUTUP  (11) (12)
  SENSOR LOOP A (13) (14) GND
  SENSOR LOOP B (15) (16) TOMBOL MOBIL
           3,3V (17) (18) TOMBOL MOTOR
                (19) (20) GND
                (21) (22) cadangan
                (23) (24)
            GND (25) (26)
                (27) (28)
       cadangan (29) (30) GND
       cadangan (31) (32)
                (33) (34) GND
                (35) (36)
                (37) (38)
            GND (39) (40)
```

---

## 3. Mencari chip dan line GPIO di board

Program tidak memakai nomor pin fisik. Program memakai **nama chip** dan
**nomor line** (contoh `{"chip": "gpiochip1", "offset": 4}`), karena itu
cara standar Linux (`/dev/gpiochipN`). Angka di `contoh/orangepi-masuk.json`
hanya contoh. Isi yang benar harus dibaca di board.

Hentikan program pintu dulu supaya pin tidak sedang dipakai:

```
sudo systemctl stop parkir-pintu
sudo apt install -y gpiod
```

**Langkah 1. Lihat nama GPIO tiap pin fisik.**

```
gpio readall
```

Catat kolom `Name` untuk pin fisik 7, 11, 13, 15, 16 dan 18. Pin 7 harus
tertulis PL4. Nama Allwinner berbentuk `P` + huruf bank + nomor, misalnya
`PL4` = bank L, nomor 4.

**Langkah 2. Lihat daftar chip.**

```
gpiodetect
```

Biasanya ada satu chip untuk bank PA sampai PK (pinctrl utama) dan satu
chip untuk bank PL dan PM (pinctrl "r", alamatnya biasanya berawal 7...).
Nama dan jumlah line tiap chip tampil di sini.

**Langkah 3. Cari line-nya.**

```
gpioinfo gpiochip0
gpioinfo gpiochip1
```

- Jika line punya nama (misalnya `"PL4"`), nomor line ada di depannya.
- Jika line tidak bernama, hitung: nomor line = (urutan bank di chip itu x 32)
  + nomor pin. Di chip PL/PM: PL = 0, PM = 1, jadi **PL4 = line 4**. Di chip
  utama: PA = 0, PB = 1, PC = 2, ... jadi misalnya PB5 = 1 x 32 + 5 = 37.
  Rumus ini umum untuk Allwinner, tetapi **wajib dipastikan dengan
  langkah 4**.
- Jika kolom `used` atau nama pemakai (consumer) terisi, pin itu dipakai
  driver lain. Pilih pin cadangan.

Wizard setup juga menampilkan daftar chip dan line beserta yang sedang
dipakai (tombol per chip).

**Langkah 4. Pastikan dengan multimeter.** Ukur antara pin fisik dan GND
(pin 6), tanpa relay tersambung.

libgpiod versi 1.x (Debian 12, Ubuntu 22.04):

```
# keluar: pin harus 3,3 V selama 3 detik lalu kembali 0 V
sudo gpioset --mode=time --sec=3 gpiochip1 4=1

# masuk: baca nilai dengan pull-up, lalu sambungkan pin ke GND dan baca lagi
sudo gpioget -B pull-up gpiochip1 5
sudo gpiomon -B pull-up gpiochip1 5     # tampilkan setiap perubahan, Ctrl+C untuk berhenti
```

libgpiod versi 2.x (perintahnya sedikit berbeda):

```
sudo gpioset -c gpiochip1 -t 3s,0 4=1
sudo gpioget -c gpiochip1 -b pull-up 5
sudo gpiomon -c gpiochip1 -b pull-up 5
```

Cek versi dengan `gpioset --version`. Ganti `gpiochip1`, `4` dan `5`
dengan hasil langkah 3.

Tulis hasilnya di tabel ini sebelum mengisi wizard:

| Fungsi | Pin fisik | Nama GPIO | Chip | Line | Sudah diukur? |
|---|---|---|---|---|---|
| Relay buka | 7 | PL4 | | | |
| Relay tutup | 11 | | | | |
| Loop A | 13 | | | | |
| Loop B | 15 | | | | |
| Tombol mobil | 16 | | | | |
| Tombol motor | 18 | | | | |

---

## 4. Menyambung relay ke palang

### Aturan dasar

- GPIO hanya 3,3 V dengan arus kecil. **Jangan menyambung GPIO langsung ke
  palang atau ke kumparan relay.** Selalu lewat modul relay dengan
  optocoupler (atau transistor).
- Kontak relay disambung ke **input dry contact** di kontroler palang
  (biasanya bertuliskan OPEN/UP, CLOSE/DOWN, STOP dan COM/GND). Dry contact
  artinya relay hanya menghubungkan dua terminal itu, tanpa memberi
  tegangan dari luar.
- Pengaman palang (loop anti-jatuh dan photocell/sensor infra merah palang)
  **tetap disambung langsung ke kontroler palang**, bukan lewat Orange Pi.
  Kalau Orange Pi mati, palang tetap tidak boleh menutup di atas mobil.

### Modul yang disarankan

Modul relay 2 channel 5 V dengan optocoupler dan jumper **JD-VCC** (modul
umum dengan relay SRD-05VDC). Modul seperti ini biasanya aktif **LOW**
(relay menyala saat input ditarik ke 0 V).

### Kabel sisi Orange Pi

Lepas jumper JD-VCC supaya kumparan relay memakai catu daya sendiri:

```
Orange Pi                         Modul relay 2 ch
---------                         ----------------
pin 1  (3,3 V)  ----------------> VCC   (sisi logika / LED optocoupler)
pin 6  (GND)    ----------------> GND
pin 7  (relay buka)  -----------> IN1
pin 11 (relay tutup) -----------> IN2   (jika dipakai)

Catu daya 5 V terpisah            Modul relay
----------------------            -----------
+5 V  --------------------------> JD-VCC  (jumper JD-VCC dilepas)
0 V   --------------------------> GND (di header JD-VCC)
```

VCC sisi logika sengaja diberi **3,3 V**, bukan 5 V. Jika VCC 5 V dan
GPIO hanya 3,3 V, modul aktif LOW bisa tidak pernah benar-benar mati.

Isian config untuk modul aktif LOW: `"relay_active_low": true`.
Jika modul punya jumper pemicu H/L dan diset ke H (aktif HIGH):
`"relay_active_low": false`.

### Kabel sisi palang

```
Modul relay                Kontroler palang
-----------                ----------------
Relay 1  COM  -----------> COM / GND input
Relay 1  NO   -----------> OPEN / UP
Relay 2  COM  -----------> COM / GND input      (jika memakai tutup)
Relay 2  NO   -----------> CLOSE / DOWN
```

Nama terminal berbeda per merek palang. **Cocokkan dengan manual
kontroler palang** dan pastikan input itu memang dry contact (bukan input
yang meminta tegangan 12/24 V dari luar).

### Pulsa relay

`relay_pulse_ms` bawaan 500 ms (boleh 50 sampai 5000). Kebanyakan
kontroler palang cukup dengan 200 sampai 500 ms. Naikkan jika palang
kadang tidak bereaksi.

### Saat Orange Pi menyala ulang

Pastikan palang **tidak terbuka sendiri** saat Orange Pi dinyalakan atau
di-reboot. Tes: sambungkan modul relay tanpa palang, reboot Orange Pi, dan
amati LED relay sejak listrik masuk sampai program pintu jalan. Jika LED
relay menyala sesaat, ganti ke modul aktif HIGH (`relay_active_low: false`)
atau pin lain, lalu tes lagi.

---

## 5. Menyambung sensor loop

### Dua loop

```
  arah masuk  ->

  [ loop A ]      |palang|      [ loop B ]
  kendaraan       |      |      kendaraan
  datang          |      |      lewat
  presence_pin                  passed_pin
```

- **Loop A** di depan palang, tempat kendaraan berhenti di depan mesin
  tiket atau pemindai.
- **Loop B** di bawah atau tepat sesudah palang. Program menganggap
  kendaraan sudah lewat saat loop B **kembali kosong**, lalu menutup palang.

Loop detector (misalnya model 2 channel) dipasang dan disetel
sensitivitasnya oleh teknisi palang. Keluarannya berupa **relay** (NO, COM
dan kadang NC) per channel.

Jika loop B juga dipakai kontroler palang sebagai pengaman anti-jatuh,
pakai loop detector yang punya dua keluaran untuk channel itu, atau loop
terpisah. Jangan memindahkan pengaman palang ke Orange Pi.

### Aturan polaritas (penting)

Di kode, **semua masukan (loop A, loop B, tombol mobil, tombol motor)
memakai satu pengaturan yang sama**: `sensor_active_low`. Jadi semua
masukan harus disambung dengan cara yang sama. Panduan ini memakai
**aktif LOW**: saat aktif, pin ditarik ke GND. Dengan
`"sensor_active_low": true`, program juga menyalakan pull-up internal pin.

### Cara A (disarankan): lewat modul optocoupler

Dipakai jika kabel dari loop detector lebih dari 2 meter, atau loop
detector ada di panel 12/24 V. Pakai modul optocoupler input (misalnya
PC817 4 channel) yang inputnya sesuai tegangan panel (12 V atau 24 V).

```
Panel loop detector (12 V)          Modul optocoupler
--------------------------          -----------------
+12 V  ---------------------------> COM relay loop A
NO relay loop A  -----------------> IN1+
NO relay loop B  -----------------> IN2+    (COM relay loop B juga ke +12 V)
0 V panel  -----------------------> IN1-, IN2-

Modul optocoupler (sisi output)     Orange Pi
-------------------------------     ---------
VCC  -----------------------------> pin 1 (3,3 V)
GND  -----------------------------> pin 6 (GND)
OUT1 -----------------------------> pin 13 (loop A)
OUT2 -----------------------------> pin 15 (loop B)
```

Saat ada kendaraan, relay loop menutup, LED optocoupler menyala, dan OUT
ditarik ke GND (aktif LOW). Cek manual modul: sebagian modul membalik
logika ini. Jika terbalik, ukur dengan `gpiomon` dan sesuaikan.

### Cara B: langsung, hanya untuk kabel pendek

Hanya jika loop detector satu kotak dengan Orange Pi dan kabel di bawah
2 meter:

```
Loop detector                Orange Pi
-------------                ---------
COM relay loop A  ---------> GND (pin 9)
NO  relay loop A  ---------> pin 13
COM relay loop B  ---------> GND (pin 14)
NO  relay loop B  ---------> pin 15
```

Pastikan kontak relay itu **benar-benar kering** (tidak ada tegangan
apa pun yang ikut tersambung). Satu kesalahan di sini merusak Orange Pi.

---

## 6. Menyambung tombol tiket

Pakai tombol tekan industri (22 mm, kontak NO). Satu kaki ke GPIO, kaki
lain ke GND:

```
Tombol mobil   kaki 1 --------> pin 16
               kaki 2 --------> GND (pin 20)
Tombol motor   kaki 1 --------> pin 18
               kaki 2 --------> GND (pin 20 atau 25)
```

- Polaritas ikut `sensor_active_low` (lihat bagian 5), jadi tombol juga
  aktif LOW.
- Program sudah memakai debounce 30 ms. Untuk kabel di atas 1 meter atau
  lingkungan banyak gangguan, tambahkan kapasitor 100 nF antara pin GPIO
  dan GND, dan resistor 1 kΩ seri di kabel GPIO.
- Tombol hanya bekerja saat ada kendaraan di loop A. Tanpa loop A, tekanan
  tombol diabaikan (tercatat di log).
- Untuk pintu yang hanya satu jenis kendaraan, cukup isi satu tombol.

---

## 7. Printer tiket

Kode mengirim perintah **ESC/POS** langsung ke berkas perangkat. QR dibuat
oleh printer sendiri (perintah `GS ( k`), jadi printer **harus mendukung
QR bawaan**.

Pilih printer:

- Thermal 58 mm (80 mm juga bisa), ESC/POS, **mendukung QR**.
- Untuk kios: model dengan **pemotong kertas otomatis** (autocutter).
  Kode sudah mengirim perintah potong.
- Sambungan **USB kelas printer**, yang muncul sebagai `/dev/usb/lp0`.
- Biasanya printer kios memakai adaptor 12 V atau 24 V sendiri. Jangan
  ambil daya printer dari Orange Pi.

Cek setelah dicolok:

```
lsusb                         # printer terlihat
sudo dmesg | grep -i usblp    # contoh: usblp0: USB Bidirectional printer
ls -l /dev/usb/lp*
printf 'TES PRINTER\n\n\n\n' | sudo tee /dev/usb/lp0 > /dev/null
```

Jika printer malah muncul sebagai `/dev/ttyUSB0` atau `/dev/ttyACM0`, itu
printer serial lewat USB. Kode tetap bisa menulis ke sana, tetapi
kecepatan (baud) harus disetel dulu dengan `stty -F /dev/ttyUSB0 9600 raw`
(angka sesuai manual printer). Lebih mudah memilih printer kelas USB
printer.

### Nama tetap dengan udev

Jika ada lebih dari satu perangkat `lp`, nomornya bisa berubah. Buat nama
tetap:

```
udevadm info -a -n /dev/usb/lp0 | grep -m2 -E 'idVendor|idProduct'
```

Buat `/etc/udev/rules.d/99-parkir.rules` (ganti xxxx dan yyyy):

```
SUBSYSTEM=="usbmisc", KERNEL=="lp*", ATTRS{idVendor}=="xxxx", ATTRS{idProduct}=="yyyy", SYMLINK+="printer-tiket"
```

```
sudo udevadm control --reload-rules && sudo udevadm trigger
ls -l /dev/printer-tiket
```

Lalu isi `"printer_device": "/dev/printer-tiket"`.

---

## 8. Pemindai QR

Kode membaca pemindai sebagai **port serial**, satu baris per pindaian.
Pemindai harus diset ke mode **USB serial / USB COM / USB CDC / Virtual
COM** dengan akhiran **Enter (CR)**. Pengaturan ini biasanya dengan
memindai barcode pengaturan di manual pemindai.

Jika pemindai masih mode keyboard (HID), hasil pindaian diketik ke layar,
dan **program tidak menerimanya**.

Cek setelah dicolok:

```
ls -l /dev/serial/by-id/
sudo cat /dev/serial/by-id/usb-NAMA_PEMINDAI-if00
# pindai satu QR, isinya harus muncul sebagai satu baris
```

- Isi `scanner_device` dengan path di `/dev/serial/by-id/...`. Path ini
  tetap walau port USB dipindah atau ada perangkat serial lain. Wizard
  juga menampilkannya.
- Jika ada ModemManager, matikan supaya tidak mengganggu port
  `/dev/ttyACM*`:

```
sudo systemctl disable --now ModemManager
```

- Jika tidak ada di `/dev/serial/by-id/`, buat nama tetap dengan udev
  seperti printer, dengan `SUBSYSTEM=="tty"` dan `SYMLINK+="pemindai-qr"`.

### Hak akses

Service `parkir-pintu` berjalan sebagai **root**
(`contoh/systemd/parkir-pintu.service`), jadi GPIO, printer dan pemindai
bisa dibuka tanpa pengaturan tambahan. Jika nanti dijalankan sebagai
pengguna biasa, pengguna itu perlu masuk grup `lp` (printer), `dialout`
(serial) dan punya izin ke `/dev/gpiochip*`.

---

## 9. Listrik, ground dan panel box

- **Orange Pi:** adaptor Type-C 5 V minimal 3 A (spesifikasi resmi). Manual
  menyarankan 5 V 5 A jika banyak perangkat USB. Jangan menyalakan relay,
  printer atau kamera dari pin 5 V Orange Pi.
- **Relay:** catu daya 5 V sendiri (bagian 4).
- **Loop detector dan palang:** catu daya bawaan panel palang.
- **Kamera:** dari switch PoE.
- **Ground bersama:** GND Orange Pi harus tersambung ke GND sisi logika
  modul relay dan modul optocoupler. Jangan sambungkan GND Orange Pi ke
  bodi palang atau ke ground 220 V.
- Pasang **UPS kecil** untuk Orange Pi, switch dan printer. Program tetap
  jalan tanpa internet, tetapi tidak tanpa listrik.
- **Jam:** waktu masuk di tiket diambil dari jam Orange Pi. Board punya
  titik solder baterai RTC. Pasang baterai RTC supaya jam tetap benar
  setelah listrik padam dan internet belum tersambung. Cek dengan
  `timedatectl`.
- Pasang di **panel box tertutup** (minimal IP54 untuk luar ruangan), dengan
  heatsink atau kipas untuk Orange Pi, terminal block untuk semua kabel
  sinyal, dan kabel sinyal dipisah dari kabel 220 V.

---

## 10. Jaringan dan port

### Port yang dipakai program

| Port | Di mana | Didengarkan di | Fungsi | Dibuka ke mana |
|---|---|---|---|---|
| 8081/tcp | Orange Pi | `127.0.0.1` (bawaan) | Panel pintu | hanya dari Orange Pi sendiri (layar HDMI atau terowongan SSH) |
| 8081/tcp | Orange Pi | semua jaringan | Wizard setup, hanya saat config belum ada atau dengan `-setup` | jaringan lokal tepercaya, selama setup saja |
| 8883/tcp | VPS | semua jaringan | MQTT dengan TLS (Mosquitto) | dibuka di VPS untuk semua pintu |
| 1883/tcp | VPS | `127.0.0.1` | MQTT tanpa TLS untuk server di VPS yang sama | jangan dibuka ke luar |
| 8080/tcp | VPS | `127.0.0.1` (bawaan) | HTTP server dan API admin | jangan dibuka ke luar; akses lewat Tailscale, terowongan SSH, atau reverse proxy HTTPS (443) |
| 123/udp | Orange Pi ke luar | | Sinkron jam (NTP) | keluar ke internet |
| 41641/udp, 443/tcp | Orange Pi dan VPS ke luar | | Tailscale | keluar saja, tidak perlu port masuk |
| 554/tcp | Kamera | jaringan lokal | RTSP (video) | hanya jaringan lokal pintu |
| 80/tcp | Kamera | jaringan lokal | Halaman pengaturan kamera dan ONVIF | hanya jaringan lokal pintu |

Ringkasnya, **Orange Pi tidak perlu port masuk dari internet sama sekali**.
Orange Pi hanya perlu keluar ke `VPS:8883`, NTP, dan Tailscale.

### Yang diminta ke IT mall

- Satu port jaringan (atau VLAN) per pintu, dengan internet keluar ke
  port 8883 (MQTT TLS) dan 443 (Tailscale dan pembaruan).
- IP tetap atau DHCP reservation untuk Orange Pi dan kamera.
- Jika jaringan mall sering putus: router 4G cadangan. Program tetap
  bekerja offline dan mengirim data saat tersambung lagi.

### Firewall Orange Pi (ufw)

```
sudo apt install -y ufw
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow in on tailscale0          # SSH dan lainnya hanya lewat Tailscale
# selama setup saja, ganti dengan jaringan lokal lokasi:
sudo ufw allow from 192.168.1.0/24 to any port 8081 proto tcp
sudo ufw enable
# setelah setup selesai:
sudo ufw delete allow from 192.168.1.0/24 to any port 8081 proto tcp
```

### Firewall VPS

Buka hanya 8883/tcp (MQTT TLS), 443/tcp jika memakai reverse proxy
HTTPS, dan SSH (atau SSH hanya lewat Tailscale). Port 1883 dan 8080
sudah terikat ke `127.0.0.1`. Perintahnya ada di [VPS.md](VPS.md),
langkah 6.

### Tailscale

Pasang Tailscale di VPS dan setiap Orange Pi, lalu masuk ke akun yang sama.

```
curl -fsSL https://tailscale.com/install.sh | sh
sudo tailscale up --hostname=mall-a-masuk-1
tailscale status
```

Membuka panel pintu dari laptop lewat Tailscale:

```
ssh -L 8081:127.0.0.1:8081 root@mall-a-masuk-1
# lalu buka http://localhost:8081 di laptop
```

### Tes jaringan dari Orange Pi

```
nc -vz parkir.contoh-domain.id 8883
openssl s_client -connect parkir.contoh-domain.id:8883 -CAfile /etc/parkir/ca.crt </dev/null | grep -E 'Verify return code'
timedatectl                       # "System clock synchronized: yes"
```

---

## 11. Kamera CCTV

> **Penting:** kode tahap 1 **belum memakai kamera sama sekali**.
> Pembacaan plat nomor (ANPR) ada di tahap berikutnya dan direncanakan
> berjalan di Orange Pi itu sendiri (NPU 3 TOPS). Kamera boleh dipasang
> sekarang supaya kabel dan posisinya beres, dan supaya bisa mulai
> merekam contoh gambar plat dari lokasi asli.

### Memilih kamera

- Kamera IP dengan **RTSP** dan **ONVIF**.
- **PoE** (802.3af), supaya satu kabel LAN untuk data dan listrik.
- Resolusi 2 MP (1920 x 1080) sudah cukup untuk plat jika jaraknya pas.
- Video **H.264** (lebih mudah diolah daripada H.265).
- Lensa **varifocal** (misalnya 2,8 sampai 12 mm), supaya plat bisa
  diperbesar sesuai jarak.
- **WDR** (untuk lampu depan mobil), **IR** untuk malam, dan **shutter yang
  bisa diatur**. Kamera khusus LPR/ANPR lebih baik, tetapi tidak wajib.

### Kabel

```
Kamera --(LAN Cat6, maks 100 m)--> Switch PoE <--(LAN)--> Orange Pi
                                        |
                                    ke jaringan mall
```

Orange Pi dan kamera sebaiknya di switch dan subnet yang sama.

### Posisi

Ini pedoman umum pemasangan kamera plat, bukan angka dari pabrik
tertentu:

- Arahkan ke **tempat kendaraan berhenti di loop A** (depan mesin tiket
  atau pemindai), supaya plat diam saat difoto.
- Jarak kamera ke plat sekitar **3 sampai 6 meter**.
- Tinggi kamera sekitar **1 sampai 1,5 meter**; sudut ke bawah dan ke
  samping masing-masing **tidak lebih dari 30 derajat**.
- Lebar plat di gambar sekitar **130 sampai 150 piksel atau lebih** di
  resolusi 1080p. Atur zoom lensa sampai tercapai.
- Pintu masuk membaca plat depan. Motor juga punya plat depan, tetapi
  kecil, jadi perlu zoom lebih besar atau kamera kedua.
- Hindari kamera menghadap matahari pagi/sore atau lampu jalan langsung.

### Pengaturan kamera

1. Beri **IP tetap** (misalnya `192.168.1.60`).
2. **Ganti sandi bawaan.** Buat akun khusus "lihat saja" untuk Orange Pi.
3. Matikan fitur cloud/P2P dan UPnP. Kamera tidak perlu internet.
4. Jam kamera ikut NTP yang sama dengan Orange Pi.
5. Stream utama: 1920 x 1080, H.264, 15 sampai 25 fps.
   Stream kedua: 640 x 360 untuk pratinjau.
6. Untuk plat: shutter tetap sekitar 1/500 s atau lebih cepat, WDR menyala,
   IR otomatis. Malam hari plat bisa terlalu terang karena IR; turunkan
   kekuatan IR atau shutter jika plat "putih semua".

### Alamat RTSP

Formatnya beda per merek. Contoh umum (cek manual kamera):

| Merek | Stream utama |
|---|---|
| Hikvision | `rtsp://USER:SANDI@192.168.1.60:554/Streaming/Channels/101` (stream kedua `102`) |
| Dahua | `rtsp://USER:SANDI@192.168.1.60:554/cam/realmonitor?channel=1&subtype=0` (stream kedua `subtype=1`) |
| Merek lain | cari dengan aplikasi ONVIF Device Manager, atau lihat manual |

Jika sandi berisi karakter seperti `@`, `:` atau `#`, tulis dalam bentuk
URL-encode (misalnya `@` menjadi `%40`).

### Tes stream di Orange Pi

```
sudo apt install -y ffmpeg

# info stream (codec, resolusi, fps)
ffprobe -rtsp_transport tcp "rtsp://USER:SANDI@192.168.1.60:554/Streaming/Channels/101"

# ambil satu foto
ffmpeg -rtsp_transport tcp -i "rtsp://USER:SANDI@192.168.1.60:554/Streaming/Channels/101" -frames:v 1 -q:v 2 cek-kamera.jpg

# rekam 10 detik tanpa diolah ulang
ffmpeg -rtsp_transport tcp -i "rtsp://USER:SANDI@192.168.1.60:554/Streaming/Channels/101" -t 10 -c copy cek-kamera.mp4
```

Buka `cek-kamera.jpg` dan periksa: plat terbaca mata, tidak kabur, lebar
plat cukup. Ulangi saat **malam** dan saat ada mobil dengan lampu menyala.
Saat merekam, cek beban CPU dengan `top`.

Simpan contoh foto dari lokasi (siang, malam, hujan, mobil dan motor).
Foto ini berguna untuk menguji dan melatih pembaca plat nanti.

### Yang nanti dibutuhkan tahap pembacaan plat

Belum ada di kode. Rencana isian yang kemungkinan dibutuhkan:

- Alamat RTSP stream utama dan akun kamera (lihat saja).
- Kapan memotret: saat loop A aktif (sudah ada sinyalnya).
- Area plat di gambar (kotak potong) supaya proses lebih ringan.
- Format plat Indonesia, termasuk warna dasar putih (baru) dan hitam (lama).

---

## 12. Mengisi config pintu

Cara termudah: jalankan wizard (lihat README bagian memasang di Orange
Pi), pilih mode **asli**, lalu isi chip dan line dari tabel di bagian 3.

Contoh isi bagian `hardware` untuk pintu masuk. **Angka chip dan line di
sini contoh**, ganti dengan hasil pengecekan di board:

```json
"hardware": {
  "mode": "real",
  "gate_open_pin":  { "chip": "gpiochip1", "offset": 4 },
  "gate_close_pin": { "chip": "", "offset": 0 },
  "relay_active_low": true,
  "relay_pulse_ms": 500,
  "presence_pin": { "chip": "gpiochipX", "offset": 0 },
  "passed_pin":   { "chip": "gpiochipX", "offset": 0 },
  "sensor_active_low": true,
  "button_pins": {
    "car":        { "chip": "gpiochipX", "offset": 0 },
    "motorcycle": { "chip": "gpiochipX", "offset": 0 }
  },
  "printer_device": "/dev/printer-tiket",
  "scanner_device": ""
}
```

Pintu keluar: kosongkan `button_pins` dan `printer_device`, isi
`scanner_device` dengan path `/dev/serial/by-id/...`.

Chip yang dikosongkan (`""`) berarti tidak dipakai. Wizard menolak jika
dua fungsi memakai pin yang sama atau pin sedang dipakai driver lain.

---

## 13. Urutan pemasangan

**A. Di meja (sebelum ke lokasi)**

1. Tulis image Linux Orange Pi, nyalakan, perbarui sistem.
2. Atur nama host (misalnya `mall-a-masuk-1`), zona waktu
   `sudo timedatectl set-timezone Asia/Jakarta`, dan pastikan NTP jalan.
3. Pasang baterai RTC jika ada.
4. Pasang Tailscale dan SSH. Pasang `parkir-pintu` dan service systemd
   (README).
5. Jalankan `gpio readall`, `gpiodetect`, `gpioinfo`, isi tabel di
   bagian 3, dan ukur tiap pin dengan multimeter.
6. Rakit modul relay, modul optocoupler dan tombol di papan percobaan.
   Ganti palang dengan multimeter (mode tes sambung) atau lampu kecil.
7. Colok printer dan pemindai, tes dengan perintah di bagian 7 dan 8.
8. Isi wizard mode asli. Tes alur lengkap di meja: tutup kontak loop A
   (pakai kabel atau saklar), tekan tombol, tiket keluar, relay klik,
   lalu buka-tutup kontak loop B, palang "menutup".
9. Tes reboot: relay tidak boleh klik sendiri.

**B. Di lokasi**

1. Pasang panel box, catu daya, UPS, switch PoE.
2. Tarik kabel LAN, minta IP tetap, tes `nc -vz VPS 8883` dan `timedatectl`.
3. Teknisi palang memasang dan menyetel loop detector dan pengaman palang.
   Tes palang dengan remote atau tombolnya sendiri dulu.
4. Sambungkan relay ke input OPEN (dan CLOSE) kontroler palang.
5. Sambungkan keluaran loop detector ke modul optocoupler.
6. Pasang tombol, printer dan pemindai di kios.
7. Tes per perangkat (bagian 14), lalu tes dengan mobil dan motor asli.
8. Pasang kamera, setel posisi dan zoom, tes stream siang dan malam.
9. Tutup port 8081 dari jaringan lokal setelah setup selesai.

---

## 14. Daftar tes per perangkat

Hentikan program pintu (`sudo systemctl stop parkir-pintu`) untuk tes
pin langsung. Tes alur dilakukan dengan program jalan
(`journalctl -u parkir-pintu -f` untuk melihat log).

| Perangkat | Tes | Hasil yang benar |
|---|---|---|
| Pin keluar (relay) | `gpioset` 3 detik, ukur pin ke GND | 3,3 V lalu 0 V |
| Modul relay | `gpioset` ke pin relay | relay klik, LED menyala, kontak NO-COM tersambung (multimeter) |
| Relay saat boot | reboot Orange Pi | relay tidak klik sendiri |
| Palang | program jalan, alur tiket | palang naik sekali per tiket, tidak naik saat tombol ditekan tanpa kendaraan |
| Loop A | `gpiomon` lalu mobil masuk ke loop A | nilai berubah saat mobil datang dan pergi |
| Loop B | `gpiomon` lalu mobil lewat palang | nilai berubah; dengan program jalan, palang menutup setelah mobil lepas dari loop B |
| Pengaman palang | lepas Orange Pi, masukkan mobil di bawah palang | palang tidak turun (pengaman palang sendiri) |
| Tombol | `gpiomon`, tekan tombol | satu perubahan per tekanan, tidak berkedip berkali-kali |
| Printer | `printf ... > /dev/usb/lp0`, lalu alur tiket | teks tercetak; tiket berisi QR yang bisa dipindai HP; kertas terpotong |
| Pemindai | `sudo cat /dev/serial/by-id/...` lalu pindai tiket | isi QR muncul satu baris |
| Pintu keluar | pindai tiket dari pintu masuk | tarif tampil, palang terbuka setelah bayar |
| Jaringan | `nc -vz VPS 8883`, `openssl s_client` | tersambung, `Verify return code: 0 (ok)` |
| Offline | cabut LAN, buat 2 tiket, colok lagi | pintu tetap jalan; data terkirim ke server setelah tersambung |
| Jam | `timedatectl`, lalu cabut listrik dan internet sebentar | jam tetap benar (dengan baterai RTC) |
| Kamera | `ffprobe`, ambil foto siang dan malam | stream terbaca, plat jelas di foto |

---

## 15. Sumber dan yang belum dipastikan

Sumber:

- Halaman produk resmi Orange Pi 4 Pro di orangepi.org: SoC Allwinner A733,
  catu daya Type-C 5 V 3 A, header 40 pin (GPIO, UART, I2C, SPI, PWM),
  Gigabit Ethernet, titik solder baterai RTC, NPU 3 TOPS.
- Manual pengguna resmi Orange Pi 4 Pro v1.4 (bagian 3.15 sampai 3.17):
  28 GPIO 3,3 V di header 40 pin, pin 7 = GPIO PL4 (wPi 2), wiringOP sudah
  terpasang dan `gpio readall` menampilkan tabel pin.
- Kode di repo ini: `internal/perangkat`, `internal/konfig/lokal.go`,
  `cmd/pintu/main.go`, `contoh/`.

Belum dipastikan (cek di board):

- Nama GPIO dan nomor line untuk semua pin selain pin 7.
- Letak 3,3 V, 5 V dan GND diasumsikan sama dengan tata letak Raspberry Pi.
- Apakah line GPIO di kernel Orange Pi punya nama (misalnya `PL4`).
- Perilaku pin saat boot (pengaruhnya ke relay).
- Semua bagian printer, pemindai, relay dan palang belum diuji dengan
  perangkat asli.
