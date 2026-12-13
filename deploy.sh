#!/usr/bin/env bash
# Kirim program parkir ke Orange Pi atau VPS dengan satu perintah:
# build di laptop, salin lewat SSH, pasang, lalu restart service-nya.
#
#   ./deploy.sh pintu orangepi@192.168.1.50
#   ./deploy.sh pintu orangepi@mall-a-masuk-1 orangepi@mall-a-keluar-1
#   ./deploy.sh server root@parkir.contoh-domain.id
#
# Pilihan:
#   --arch ARCH   arsitektur tujuan (bawaan: pintu arm64, server amd64)
#   --dry-run     hanya build dan tampilkan perintah yang akan dijalankan
#
# Config di tujuan (/etc/parkir/...) tidak pernah ditimpa.
set -euo pipefail

pakai() {
	sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'
	exit "${1:-0}"
}

peran=""
arch=""
dry_run=0
tujuan=()

while [ $# -gt 0 ]; do
	case "$1" in
	-h | --help) pakai 0 ;;
	--arch)
		[ $# -ge 2 ] || { echo "--arch butuh nilai, misalnya arm64" >&2; exit 2; }
		arch="$2"
		shift 2
		;;
	--arch=*) arch="${1#--arch=}"; shift ;;
	--dry-run) dry_run=1; shift ;;
	-*) echo "pilihan tidak dikenal: $1" >&2; pakai 2 ;;
	*)
		if [ -z "$peran" ]; then peran="$1"; else tujuan+=("$1"); fi
		shift
		;;
	esac
done

case "$peran" in
pintu) arch="${arch:-arm64}" ;;
server) arch="${arch:-amd64}" ;;
*) echo "tulis pintu atau server sebagai kata pertama" >&2; pakai 2 ;;
esac
[ ${#tujuan[@]} -gt 0 ] || { echo "tulis alamat tujuan, misalnya orangepi@192.168.1.50" >&2; pakai 2; }

cd "$(dirname "$0")"
kerja="$(mktemp -d "${TMPDIR:-/tmp}/parkir-deploy.XXXXXX")"
trap 'rm -rf -- "$kerja"' EXIT

versi="$(git describe --tags --always --dirty 2>/dev/null || date +%Y%m%d-%H%M)"
echo "==> Build parkir-$peran ($versi) untuk linux/$arch"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath \
	-ldflags "-s -w -X main.version=$versi" \
	-o "$kerja/parkir-$peran" "./cmd/$peran"
cp "contoh/systemd/parkir-$peran.service" "$kerja/"
[ "$peran" = server ] && cp contoh/server-vps.json "$kerja/server.json.contoh"

# Skrip yang dijalankan di tujuan (sebagai root, lewat sudo jika perlu).
cat >"$kerja/pasang.sh" <<'PASANG'
#!/bin/sh
set -eu
peran="$1"
dir="$(cd "$(dirname "$0")" && pwd)"
bin="/usr/local/bin/parkir-$peran"
unit="/etc/systemd/system/parkir-$peran.service"
config="/etc/parkir/$peran.json"

mkdir -p /etc/parkir /var/lib/parkir
chmod 0750 /etc/parkir

if [ "$peran" = server ]; then
	if ! id parkir >/dev/null 2>&1; then
		useradd --system --home-dir /var/lib/parkir --shell /usr/sbin/nologin parkir
		echo "Pengguna sistem 'parkir' dibuat."
	fi
	chown parkir:parkir /var/lib/parkir
	chgrp parkir /etc/parkir
	install -m 0640 -o root -g parkir "$dir/server.json.contoh" /etc/parkir/server.json.contoh
fi

# Program lama disimpan sebagai .lama supaya bisa dikembalikan.
[ -f "$bin" ] && cp -p "$bin" "$bin.lama"
install -m 0755 "$dir/parkir-$peran" "$bin.baru"
mv -f "$bin.baru" "$bin"
echo "Program terpasang: $bin"

if [ ! -f "$unit" ]; then
	install -m 0644 "$dir/parkir-$peran.service" "$unit"
	echo "Service baru dipasang: $unit"
elif ! cmp -s "$dir/parkir-$peran.service" "$unit"; then
	echo "Catatan: $unit berbeda dengan contoh di repo dan tidak diubah."
fi
systemctl daemon-reload
systemctl enable "parkir-$peran" >/dev/null 2>&1

case "$dir" in /tmp/parkir-deploy.*) rm -rf -- "$dir" ;; esac

if [ "$peran" = server ]; then
	if [ ! -f "$config" ]; then
		echo
		echo "Config $config belum ada, jadi server belum dijalankan."
		echo "Salin contohnya, isi sandi dan kunci, lalu jalankan:"
		echo "  sudo cp /etc/parkir/server.json.contoh $config"
		echo "  sudo nano $config"
		echo "  sudo systemctl restart parkir-server"
		exit 0
	fi
	# Server berjalan sebagai pengguna 'parkir', jadi harus bisa membaca config.
	chown root:parkir "$config"
	chmod 0640 "$config"
fi

systemctl restart "parkir-$peran"
sleep 2
if systemctl is-active --quiet "parkir-$peran"; then
	echo "parkir-$peran berjalan."
	if [ "$peran" = pintu ] && [ ! -f "$config" ]; then
		echo "Config belum ada: wizard setup terbuka di port 8081."
		echo "Kode setup: journalctl -u parkir-pintu -n 20"
	fi
else
	echo "parkir-$peran gagal berjalan. Log terakhir:"
	journalctl -u "parkir-$peran" -n 20 --no-pager || true
	echo "Kembalikan program lama: sudo mv $bin.lama $bin && sudo systemctl restart parkir-$peran"
	exit 1
fi
PASANG
chmod +x "$kerja/pasang.sh"

# Satu sambungan SSH dipakai ulang, jadi sandi SSH cukup diketik sekali.
ssh_opts=(-o ControlMaster=auto -o "ControlPath=$kerja/ssh-%C" -o ControlPersist=60)

jalan() {
	if [ "$dry_run" = 1 ]; then
		printf '   '
		printf '%q ' "$@"
		echo
	else
		"$@"
	fi
}

gagal=()
for t in "${tujuan[@]}"; do
	echo "==> Kirim ke $t"
	if [ "$dry_run" = 1 ]; then
		remote="/tmp/parkir-deploy.CONTOH"
	else
		remote="$(ssh "${ssh_opts[@]}" "$t" 'mktemp -d /tmp/parkir-deploy.XXXXXX')" || { gagal+=("$t"); continue; }
	fi
	berkas=("$kerja/parkir-$peran" "$kerja/parkir-$peran.service" "$kerja/pasang.sh")
	[ "$peran" = server ] && berkas+=("$kerja/server.json.contoh")
	if ! jalan scp -q "${ssh_opts[@]}" "${berkas[@]}" "$t:$remote/"; then
		gagal+=("$t")
		continue
	fi
	# sudo hanya dipakai jika masuk bukan sebagai root.
	if ! jalan ssh -t "${ssh_opts[@]}" "$t" \
		"if [ \"\$(id -u)\" = 0 ]; then sh $remote/pasang.sh $peran; else sudo sh $remote/pasang.sh $peran; fi"; then
		gagal+=("$t")
	fi
	[ "$dry_run" = 1 ] || ssh "${ssh_opts[@]}" -O exit "$t" 2>/dev/null || true
done

if [ ${#gagal[@]} -gt 0 ]; then
	echo "==> Gagal di: ${gagal[*]}" >&2
	exit 1
fi
echo "==> Selesai"
