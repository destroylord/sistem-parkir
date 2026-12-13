package konfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"parkir/internal/perangkat"
)

// Local adalah config dasar yang disimpan di Orange Pi (misalnya
// /etc/parkir/pintu.json). Peran pintu, tarif dan tampilan tidak ada di
// sini karena dikirim server lewat MQTT.
type Local struct {
	Site      string    `json:"site"`
	Device    string    `json:"device"`
	TicketKey string    `json:"ticket_key"`
	DB        string    `json:"db"`
	MQTT      LocalMQTT `json:"mqtt"`
	Panel     struct {
		Listen string `json:"listen"`
	} `json:"panel"`
	Hardware Hardware `json:"hardware"`
}

// LocalMQTT berisi alamat dan akun broker untuk pintu ini.
type LocalMQTT struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
	CAFile   string `json:"ca_file"`
}

// PinSet berisi pin tombol tiket per jenis kendaraan.
type PinSet struct {
	Car        perangkat.Pin `json:"car"`
	Motorcycle perangkat.Pin `json:"motorcycle"`
}

// Hardware berisi perangkat keras yang terpasang di pintu.
type Hardware struct {
	Mode            string        `json:"mode"` // sim atau real
	SimTicketDir    string        `json:"sim_ticket_dir,omitempty"`
	GateOpenPin     perangkat.Pin `json:"gate_open_pin"`
	GateClosePin    perangkat.Pin `json:"gate_close_pin"`
	RelayActiveLow  bool          `json:"relay_active_low"`
	RelayPulseMs    int           `json:"relay_pulse_ms"`
	PresencePin     perangkat.Pin `json:"presence_pin"`
	PassedPin       perangkat.Pin `json:"passed_pin"`
	SensorActiveLow bool          `json:"sensor_active_low"`
	ButtonPins      PinSet        `json:"button_pins"`
	PrinterDevice   string        `json:"printer_device"`
	ScannerDevice   string        `json:"scanner_device"`
}

// Mode perangkat keras.
const (
	ModeSim  = "sim"
	ModeReal = "real"
)

// MinTicketKey sama dengan batas di server.
const MinTicketKey = 16

// Real bernilai true jika pintu memakai perangkat keras asli.
func (l Local) Real() bool { return l.Hardware.Mode == ModeReal }

// ApplyDefaults mengisi nilai bawaan yang kosong.
func (l *Local) ApplyDefaults() {
	if l.DB == "" {
		l.DB = "pintu.db"
	}
	if l.Panel.Listen == "" {
		l.Panel.Listen = "127.0.0.1:8081"
	}
	if l.Hardware.Mode == "" {
		l.Hardware.Mode = ModeSim
	}
}

var chipName = regexp.MustCompile(`^(/dev/)?gpiochip[0-9]+$`)

// Validate memeriksa config lokal tanpa menyentuh berkas. Pesan error
// ditujukan untuk orang yang memasang pintu.
func (l Local) Validate() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	if l.Site == "" || l.Device == "" {
		add("nama lokasi dan nama pintu wajib diisi")
	}
	if strings.ContainsAny(l.Site+l.Device, "/+# ") {
		add("nama lokasi dan nama pintu tidak boleh berisi spasi, /, + atau #")
	}
	if len(l.TicketKey) < MinTicketKey {
		add("kunci tiket minimal %d karakter dan harus sama dengan ticket_key lokasi ini di server", MinTicketKey)
	}
	if l.MQTT.URL != "" {
		u, err := url.Parse(l.MQTT.URL)
		switch {
		case err != nil || u.Host == "":
			add("alamat server MQTT harus seperti tls://parkir.domain.id:8883")
		case !map[string]bool{"mqtt": true, "tcp": true, "tls": true, "ssl": true, "mqtts": true}[u.Scheme]:
			add("alamat server MQTT harus diawali tls:// atau mqtt://, bukan %s://", u.Scheme)
		case u.Port() == "":
			add("alamat server MQTT perlu nomor port, misalnya :8883")
		}
		if l.MQTT.CAFile != "" && err == nil && u.Scheme != "tls" && u.Scheme != "ssl" && u.Scheme != "mqtts" {
			add("sertifikat CA hanya dipakai dengan alamat tls://")
		}
	}
	if l.DB == "" {
		add("lokasi database wajib diisi")
	}
	if l.Panel.Listen != "" {
		if _, _, err := net.SplitHostPort(l.Panel.Listen); err != nil {
			add("alamat panel harus seperti 127.0.0.1:8081")
		}
	}
	hw := l.Hardware
	switch hw.Mode {
	case "", ModeSim:
	case ModeReal:
		if !hw.GateOpenPin.Valid() {
			add("pin relay buka palang wajib diisi")
		}
		if hw.RelayPulseMs != 0 && (hw.RelayPulseMs < 50 || hw.RelayPulseMs > 5000) {
			add("lama pulsa relay harus 50 sampai 5000 ms")
		}
		seen := map[perangkat.Pin]string{}
		for _, p := range []struct {
			name string
			pin  perangkat.Pin
		}{
			{"relay buka palang", hw.GateOpenPin},
			{"relay tutup palang", hw.GateClosePin},
			{"sensor kendaraan datang", hw.PresencePin},
			{"sensor kendaraan lewat", hw.PassedPin},
			{"tombol tiket mobil", hw.ButtonPins.Car},
			{"tombol tiket motor", hw.ButtonPins.Motorcycle},
		} {
			if !p.pin.Valid() {
				continue
			}
			if !chipName.MatchString(p.pin.Chip) {
				add("%s: nama chip %q tidak dikenal, pakai misalnya gpiochip1", p.name, p.pin.Chip)
			}
			if p.pin.Offset < 0 || p.pin.Offset > 1023 {
				add("%s: nomor line harus 0 sampai 1023", p.name)
			}
			k := perangkat.Pin{Chip: strings.TrimPrefix(p.pin.Chip, "/dev/"), Offset: p.pin.Offset}
			if other, dup := seen[k]; dup {
				add("%s dan %s memakai pin yang sama (%s line %d)", other, p.name, k.Chip, k.Offset)
			}
			seen[k] = p.name
		}
		for name, dev := range map[string]string{"printer": hw.PrinterDevice, "pemindai": hw.ScannerDevice} {
			if dev != "" && !strings.HasPrefix(dev, "/dev/") {
				add("perangkat %s harus berkas di /dev, misalnya /dev/usb/lp0", name)
			}
		}
	default:
		add("mode perangkat harus sim atau real, bukan %q", hw.Mode)
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// LoadLocal membaca config lokal. Jika berkas tidak ada, error-nya
// memenuhi errors.Is(err, os.ErrNotExist).
func LoadLocal(path string) (Local, error) {
	var l Local
	b, err := os.ReadFile(path)
	if err != nil {
		return l, fmt.Errorf("membaca %s: %w", path, err)
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return l, fmt.Errorf("isi %s bukan JSON yang sah: %w", path, err)
	}
	return l, nil
}

// SaveLocal menulis config lokal dengan izin 0600 (hanya pemilik yang bisa
// membaca), karena berisi sandi pintu dan kunci tiket. Berkas ditulis ke
// berkas sementara lalu diganti namanya, jadi config lama tidak rusak jika
// listrik mati saat menyimpan.
func SaveLocal(path string, l Local) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pintu-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
