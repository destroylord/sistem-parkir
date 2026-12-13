package konfig

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"parkir/internal/perangkat"
)

func realLocal() Local {
	var l Local
	l.Site, l.Device = "mall-a", "masuk-1"
	l.TicketKey = "kunci-rahasia-panjang-sekali"
	l.DB = "/var/lib/parkir/pintu.db"
	l.MQTT = LocalMQTT{URL: "tls://parkir.contoh.id:8883", Username: "mall-a-masuk-1", Password: "rahasia"}
	l.Hardware.Mode = ModeReal
	l.Hardware.GateOpenPin = perangkat.Pin{Chip: "gpiochip1", Offset: 0}
	l.Hardware.PresencePin = perangkat.Pin{Chip: "gpiochip1", Offset: 1}
	l.Hardware.RelayPulseMs = 500
	l.Hardware.PrinterDevice = "/dev/usb/lp0"
	return l
}

func TestContohConfigsValid(t *testing.T) {
	for _, f := range []string{"masuk-1.json", "keluar-1.json", "orangepi-masuk.json"} {
		l, err := LoadLocal(filepath.Join("..", "..", "contoh", f))
		if err != nil {
			t.Fatal(err)
		}
		l.ApplyDefaults()
		if err := l.Validate(); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestLocalValidateErrors(t *testing.T) {
	if err := realLocal().Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Local){
		"kunci tiket minimal 16":             func(l *Local) { l.TicketKey = "pendek" },
		"wajib diisi":                        func(l *Local) { l.Device = "" },
		"tidak boleh berisi spasi":           func(l *Local) { l.Device = "masuk 1" },
		"diawali tls:// atau mqtt://":        func(l *Local) { l.MQTT.URL = "http://parkir.contoh.id:8883" },
		"perlu nomor port":                   func(l *Local) { l.MQTT.URL = "tls://parkir.contoh.id" },
		"hanya dipakai dengan alamat tls://": func(l *Local) { l.MQTT.URL = "mqtt://x:1883"; l.MQTT.CAFile = "/etc/parkir/ca.crt" },
		"pin relay buka palang wajib":        func(l *Local) { l.Hardware.GateOpenPin = perangkat.Pin{} },
		"memakai pin yang sama":              func(l *Local) { l.Hardware.PassedPin = perangkat.Pin{Chip: "/dev/gpiochip1", Offset: 0} },
		"nama chip":                          func(l *Local) { l.Hardware.PassedPin = perangkat.Pin{Chip: "pin7", Offset: 3} },
		"nomor line harus 0 sampai 1023":     func(l *Local) { l.Hardware.PassedPin = perangkat.Pin{Chip: "gpiochip0", Offset: -1} },
		"lama pulsa relay":                   func(l *Local) { l.Hardware.RelayPulseMs = 10 },
		"berkas di /dev":                     func(l *Local) { l.Hardware.ScannerDevice = "ttyACM0" },
		"mode perangkat harus sim atau real": func(l *Local) { l.Hardware.Mode = "asli" },
		"alamat panel":                       func(l *Local) { l.Panel.Listen = "8081" },
	}
	for want, change := range cases {
		l := realLocal()
		change(&l)
		err := l.Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ingin error berisi %q, dapat %v", want, err)
		}
	}
}

func TestSimModeIgnoresPins(t *testing.T) {
	l := realLocal()
	l.Hardware.Mode = ModeSim
	l.Hardware.GateOpenPin = perangkat.Pin{}
	if err := l.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveLocalPermissionsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "etc", "parkir", "pintu.json")
	want := realLocal()
	if err := SaveLocal(path, want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("izin berkas %o, ingin 600", perm)
	}
	got, err := LoadLocal(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("isi berbeda:\n%+v\n%+v", got, want)
	}
	// Simpan ulang (menimpa) tidak meninggalkan berkas sementara.
	want.Device = "masuk-2"
	if err := SaveLocal(path, want); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Dir(path))
	if len(ents) != 1 {
		t.Fatalf("ada berkas sisa: %v", ents)
	}
	if _, err := LoadLocal(filepath.Join(dir, "tidak-ada.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ingin error berkas tidak ada, dapat %v", err)
	}
}
