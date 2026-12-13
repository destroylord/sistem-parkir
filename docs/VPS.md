# Menyiapkan VPS: Mosquitto dengan TLS, config server, dan pintu pertama

Panduan ini untuk VPS **Debian 13** yang program servernya sudah dipasang
dengan `./deploy.sh server root@ALAMAT-VPS`. Hasil akhirnya:

- Mosquitto (broker MQTT) jalan di VPS. Orange Pi tersambung lewat
  **port 8883 dengan TLS**, server di VPS lewat `127.0.0.1:1883`.
- Setiap pintu punya akun sendiri dan hanya boleh membaca dan menulis
  topiknya sendiri.
- Server parkir terisi tarif dan daftar pintu, lalu mengirim config ke
  setiap pintu begitu pintu tersambung.

Sertifikatnya memakai **CA buatan sendiri** dengan `openssl`. Cara ini
tidak butuh domain (cukup IP publik VPS), berlaku 10 tahun, dan pintu hanya
percaya pada CA ini. Sudah dicoba dengan Mosquitto 2.0 dan program pintu
dari repo ini.

Semua perintah dijalankan di VPS sebagai root. Masuk dulu:

```
ssh root@ALAMAT-VPS        # atau: ssh user@ALAMAT-VPS lalu sudo -i
```

## 0. Tentukan nama dan alamat

Isi tiga baris ini sekali di awal. Perintah di langkah berikutnya memakai
nilainya, jadi kerjakan semua langkah di jendela terminal yang sama.

```
IP=203.0.113.10            # IP publik VPS (lihat di panel penyedia VPS, atau: curl -4 ifconfig.me)
LOKASI=mall-a              # nama lokasi parkir: huruf kecil, angka, tanda -, tanpa spasi
PINTU="masuk-1 keluar-1"   # nama semua pintu di lokasi ini
```

Nama akun setiap pintu di Mosquitto adalah `LOKASI-PINTU`, misalnya
`mall-a-masuk-1`.

## 1. Pasang Mosquitto

```
apt update
apt install -y mosquitto mosquitto-clients openssl
```

## 2. Buat sertifikat TLS

CA (kunci induk) disimpan di `/root/parkir-ca`. Folder ini **jangan
dibagikan**; salin ke tempat aman sebagai cadangan. Yang dibagikan ke pintu
hanya `ca.crt`.

```
mkdir -p /root/parkir-ca && chmod 700 /root/parkir-ca && cd /root/parkir-ca

# CA sendiri, berlaku 10 tahun
openssl genrsa -out ca.key 4096
openssl req -new -key ca.key -subj "/CN=Parkir CA" -out ca.csr
printf 'basicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\nsubjectKeyIdentifier=hash\n' > ca.ext
openssl x509 -req -in ca.csr -signkey ca.key -days 3650 -sha256 -extfile ca.ext -out ca.crt

# Sertifikat Mosquitto untuk IP VPS
openssl genrsa -out server.key 2048
openssl req -new -key server.key -subj "/CN=$IP" -out server.csr
printf "basicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth\nsubjectAltName=IP:$IP\n" > server.ext
openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 3650 -sha256 -extfile server.ext -out server.crt

openssl verify -CAfile ca.crt server.crt      # harus: server.crt: OK
```

Jika nanti memakai domain (misalnya `parkir.domain.id`), ganti baris
`subjectAltName` menjadi `subjectAltName=IP:$IP,DNS:parkir.domain.id`
lalu jalankan lagi tiga perintah terakhir. Pintu harus memakai alamat yang
tertulis di sertifikat ini, persis sama.

Pasang ke Mosquitto:

```
install -m 0644 ca.crt server.crt /etc/mosquitto/certs/
install -m 0640 -g mosquitto server.key /etc/mosquitto/certs/
```

## 3. Config Mosquitto

Debian sudah punya `/etc/mosquitto/mosquitto.conf` yang membaca folder
`conf.d`. Tambahkan berkas sendiri di sana (isinya sama dengan
`contoh/mosquitto/mosquitto.conf` di repo):

```
cat > /etc/mosquitto/conf.d/parkir.conf <<'EOF'
# Broker sistem parkir. persistence sudah diatur di /etc/mosquitto/mosquitto.conf.

# Dari internet: hanya TLS.
listener 8883
certfile /etc/mosquitto/certs/server.crt
keyfile  /etc/mosquitto/certs/server.key
tls_version tlsv1.2

# Server parkir di VPS yang sama: localhost tanpa TLS.
listener 1883 127.0.0.1

allow_anonymous false
password_file /etc/mosquitto/passwd
acl_file      /etc/mosquitto/acl

# Simpan pesan untuk server selama server mati (sesi persisten).
max_queued_messages 100000
persistent_client_expiration 14d
EOF
```

Jangan tulis lagi `persistence` atau `persistence_location` di berkas ini.
Keduanya sudah ada di `mosquitto.conf`, dan Mosquitto menolak menyala
jika ada yang dobel.

## 4. Akun dan sandi

Buat sandi acak untuk server dan setiap pintu, lalu **catat** di tempat
aman. Sandi server dipakai di `server.json` (langkah 7), sandi pintu
dipakai di wizard Orange Pi (langkah 10).

```
for AKUN in server $(for P in $PINTU; do echo "$LOKASI-$P"; done); do
  echo "$AKUN  $(openssl rand -hex 16)"
done
```

Masukkan ke Mosquitto. Setiap perintah meminta sandi dua kali; tempel
sandi akun itu dari daftar tadi.

```
mosquitto_passwd -c /etc/mosquitto/passwd server     # -c hanya untuk akun pertama
for P in $PINTU; do mosquitto_passwd /etc/mosquitto/passwd "$LOKASI-$P"; done
```

`mosquitto_passwd` akan menulis peringatan soal pemilik berkas. Itu boleh
diabaikan, karena langkah 6 memberikan berkas ini ke pengguna `mosquitto`
seperti yang diminta broker.

## 5. Hak akses topik (ACL)

Server boleh semua topik parkir. Setiap pintu hanya topiknya sendiri.

```
{
  echo "user server"
  echo "topic readwrite parkir/v1/#"
  for P in $PINTU; do
    T=parkir/v1/$LOKASI/dev/$P
    echo
    echo "user $LOKASI-$P"
    printf 'topic read %s\n' $T/config $T/res parkir/v1/$LOKASI/members parkir/v1/server/status
    printf 'topic write %s\n' $T/config/ack $T/req $T/event $T/heartbeat
    echo "topic readwrite $T/status"
  done
} > /etc/mosquitto/acl
cat /etc/mosquitto/acl
```

## 6. Nyalakan Mosquitto dan buka port

```
chown mosquitto:mosquitto /etc/mosquitto/passwd /etc/mosquitto/acl
chmod 0600 /etc/mosquitto/passwd /etc/mosquitto/acl
systemctl enable mosquitto
systemctl restart mosquitto
systemctl status mosquitto --no-pager          # harus "active (running)"
tail -n 20 /var/log/mosquitto/mosquitto.log     # tidak boleh ada "Error"
```

Firewall: buka **hanya 8883**. Port 1883 dan 8080 sudah terikat ke
`127.0.0.1`, jadi tidak bisa dibuka dari luar.

```
apt install -y ufw
ufw allow OpenSSH          # jangan lupa baris ini, supaya SSH tidak terkunci
ufw allow 8883/tcp
ufw enable
ufw status
```

Jika SSH di VPS memakai port lain (bukan 22), ganti `ufw allow OpenSSH`
dengan `ufw allow NOMOR-PORT/tcp`. Banyak penyedia VPS juga punya firewall
di panelnya; jika ada, buka 8883/tcp di sana juga.

## 7. Isi config server

Buat token admin dan kunci tiket acak:

```
echo "admin_token: $(openssl rand -hex 16)"
echo "ticket_key:  $(openssl rand -hex 24)"
```

**Catat kunci tiket:** nilai yang sama nanti diisi di setiap pintu lokasi
ini. Lalu salin contoh config dan isi:

```
cp /etc/parkir/server.json.contoh /etc/parkir/server.json
nano /etc/parkir/server.json
```

Hasilnya kira-kira begini (ganti `mall-a` dengan nama lokasi Mas):

```json
{
  "db": "/var/lib/parkir/server.db",
  "http_listen": "127.0.0.1:8080",
  "admin_token": "TOKEN-ADMIN-DARI-ATAS",
  "embedded_broker": "",
  "mqtt": {
    "url": "mqtt://127.0.0.1:1883",
    "username": "server",
    "password": "SANDI-AKUN-SERVER-DARI-LANGKAH-4"
  },
  "sites": {
    "mall-a": { "ticket_key": "KUNCI-TIKET-DARI-ATAS" }
  },
  "seed": "/etc/parkir/awal.json"
}
```

Satu lokasi parkir = satu baris di `sites`. Jika nanti ada lokasi kedua,
tambahkan baris dengan kunci tiket yang berbeda.

## 8. Daftarkan tarif dan pintu

Server membaca `seed` sekali, saat databasenya masih kosong. Salin
`contoh/awal.json` dari repo ke VPS. Dari laptop, di folder repo:

```
scp contoh/awal.json root@ALAMAT-VPS:/etc/parkir/awal.json
```

Lalu di VPS, ganti `mall-uji` dengan nama lokasi, dan sesuaikan nama
pintu, tarif, dan teks layar:

```
sed -i "s/mall-uji/$LOKASI/g" /etc/parkir/awal.json
nano /etc/parkir/awal.json
chown root:parkir /etc/parkir/server.json /etc/parkir/awal.json
chmod 0640 /etc/parkir/server.json /etc/parkir/awal.json
```

Yang wajib cocok:

- `site` di setiap pintu = nama lokasi di `sites` (langkah 7).
- `device` = nama pintu yang punya akun di langkah 4 dan 5.
- `tariff_profile_id` = `id` salah satu tarif di atasnya.

## 9. Nyalakan server dan periksa

```
systemctl restart parkir-server
systemctl status parkir-server --no-pager       # harus "active (running)"
journalctl -u parkir-server -n 30 --no-pager
```

Di log harus ada `tarif awal disimpan`, `config pintu awal disimpan`,
`MQTT tersambung`, dan `config dikirim` untuk setiap pintu. Peringatan
`config belum terkirim` di awal itu wajar: config disimpan sebelum server
tersambung ke Mosquitto, lalu dikirim begitu tersambung.

Daftar pintu yang tersimpan (token dari langkah 7):

```
curl -s -u admin:TOKEN-ADMIN http://127.0.0.1:8080/api/pintu
```

Tes TLS dan akun pintu dari VPS sendiri. Perintah ini menyambung ke IP
publik lewat 8883 dengan akun pintu, persis seperti Orange Pi:

```
mosquitto_sub -h "$IP" -p 8883 --cafile /etc/mosquitto/certs/ca.crt \
  -u "$LOKASI-masuk-1" -P 'SANDI-PINTU-MASUK-1' \
  -t parkir/v1/server/status -C 1 -v -W 5
```

Hasil yang benar: `parkir/v1/server/status {"online":true,...}`.

Untuk menguji firewall, jalankan perintah yang sama dari laptop (perlu
`mosquitto-clients` dan berkas `ca.crt`:
`scp root@ALAMAT-VPS:/etc/mosquitto/certs/ca.crt .`, lalu ganti
`--cafile` menjadi `ca.crt`).

## 10. Isi wizard di Orange Pi

| Isian di wizard | Diisi dengan |
|---|---|
| Nama lokasi | nilai `LOKASI`, misalnya `mall-a` |
| Nama pintu | nama pintu ini, misalnya `masuk-1` |
| Alamat server MQTT | `tls://IP-VPS:8883`, misalnya `tls://203.0.113.10:8883` (atau `tls://domain:8883` jika domain ada di sertifikat) |
| Nama akun pintu | `LOKASI-PINTU`, misalnya `mall-a-masuk-1` |
| Sandi pintu | sandi akun ini dari langkah 4 |
| Tempel isi sertifikat CA | hasil `cat /etc/mosquitto/certs/ca.crt` di VPS, dari `-----BEGIN CERTIFICATE-----` sampai `-----END CERTIFICATE-----` |
| Kunci tiket | `ticket_key` lokasi ini di `/etc/parkir/server.json` |

Tekan **Tes sambungan**. Jika berhasil, simpan. Dalam beberapa detik pintu
menerima perannya (masuk atau keluar) dan tarifnya dari server.

Jam Orange Pi harus benar, karena sertifikat dicek terhadap tanggal.
Periksa dengan `timedatectl` (harus `System clock synchronized: yes`).

## Menambah pintu baru nanti

1. Di VPS: `mosquitto_passwd /etc/mosquitto/passwd mall-a-keluar-2`.
2. Tambah blok akunnya di `/etc/mosquitto/acl` (ulangi langkah 5 dengan
   `PINTU` berisi semua pintu, atau tambah blok secara manual).
3. `chown mosquitto:mosquitto /etc/mosquitto/passwd /etc/mosquitto/acl`
   lalu `systemctl reload mosquitto`.
4. Daftarkan pintunya ke server lewat API (seed tidak dibaca lagi karena
   database sudah berisi):

   ```
   curl -s -u admin:TOKEN-ADMIN -X PUT http://127.0.0.1:8080/api/pintu/mall-a/keluar-2 \
     -H 'Content-Type: application/json' -d '{
       "role": "exit", "vehicle_types": ["car", "motorcycle"],
       "exit_methods": ["qr_ticket"], "payment_methods": ["cash"],
       "tariff_profile_id": "mall-umum",
       "display": { "language": "id", "site_name": "Mall A", "welcome": "Terima kasih." },
       "gate": { "auto_close_seconds": 30 } }'
   ```

5. Isi wizard di Orange Pi pintu itu (langkah 10).

Tarif diubah dengan `PUT /api/tarif` (isi sama seperti satu tarif di
`awal.json`); pintu yang memakainya langsung menerima versi baru.

## Jika IP VPS berubah

Buat ulang sertifikat server saja (bagian kedua langkah 2, dengan `IP`
yang baru), pasang, lalu `systemctl restart mosquitto`. CA tetap sama, jadi
`ca.crt` di pintu tidak perlu diganti. Alamat server MQTT di wizard setiap
pintu yang perlu diubah: buka wizard lagi dengan `-setup` (caranya ada di
README, bagian wizard setup).

## Masalah umum

| Pesan | Penyebab dan jalan keluar |
|---|---|
| Wizard: `nama akun atau sandi pintu ditolak broker` | Nama akun bukan `LOKASI-PINTU` persis, sandi salah tempel, atau langkah 6 (`chown`) terlewat setelah mengubah `passwd`. |
| `certificate is valid for 203.0.113.10, not ...` | Alamat di wizard berbeda dengan yang ada di sertifikat. Pakai IP yang sama persis, atau tambahkan domain ke sertifikat (langkah 2). |
| `certificate signed by unknown authority` | Yang ditempel di wizard bukan `ca.crt` dari VPS ini. Tempel `ca.crt`, bukan `server.crt`: `server.crt` memang bisa tersambung, tapi akan gagal begitu sertifikat server dibuat ulang. |
| `certificate has expired or is not yet valid` | Jam Orange Pi salah. Periksa `timedatectl` dan sambungan internet untuk NTP. |
| Wizard: `server tidak menjawab` | Port 8883 tertutup: periksa `ufw status`, firewall di panel penyedia VPS, dan `systemctl status mosquitto`. |
| Mosquitto tidak mau menyala, log berisi `Duplicate ... value` | Ada pengaturan dobel dengan `mosquitto.conf`. Hapus baris itu dari `conf.d/parkir.conf`. |
| Pintu tersambung, tapi tidak dapat config | Pintu belum terdaftar di server (`/api/pintu`), atau nama lokasi/pintu di wizard beda dengan di server. Lihat `journalctl -u parkir-server`. |
| Log server tidak pernah menulis `MQTT tersambung` | Sandi akun `server` di `server.json` beda dengan di Mosquitto, atau Mosquitto mati. Lihat alasannya di `/var/log/mosquitto/mosquitto.log`. |

Log yang berguna:

```
journalctl -u parkir-server -f
tail -f /var/log/mosquitto/mosquitto.log
```
