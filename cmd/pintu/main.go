// Program agen pintu. Satu program untuk semua pintu; perannya (masuk atau
// keluar) dikirim server lewat config.
//
//	pintu -config perangkat.json
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"parkir/internal/perangkat"
	"parkir/internal/pintu"
)

// version diisi saat build: -ldflags "-X main.version=..."
var version = "dev"

type pinSet struct {
	Car        perangkat.Pin `json:"car"`
	Motorcycle perangkat.Pin `json:"motorcycle"`
}

type fileConfig struct {
	Site      string `json:"site"`
	Device    string `json:"device"`
	TicketKey string `json:"ticket_key"`
	DB        string `json:"db"`
	MQTT      struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
		CAFile   string `json:"ca_file"`
	} `json:"mqtt"`
	Panel struct {
		Listen string `json:"listen"`
	} `json:"panel"`
	Hardware struct {
		Mode            string        `json:"mode"` // sim atau real
		SimTicketDir    string        `json:"sim_ticket_dir"`
		GateOpenPin     perangkat.Pin `json:"gate_open_pin"`
		GateClosePin    perangkat.Pin `json:"gate_close_pin"`
		RelayActiveLow  bool          `json:"relay_active_low"`
		RelayPulseMs    int           `json:"relay_pulse_ms"`
		PresencePin     perangkat.Pin `json:"presence_pin"`
		PassedPin       perangkat.Pin `json:"passed_pin"`
		SensorActiveLow bool          `json:"sensor_active_low"`
		ButtonPins      pinSet        `json:"button_pins"`
		PrinterDevice   string        `json:"printer_device"`
		ScannerDevice   string        `json:"scanner_device"`
	} `json:"hardware"`
}

func main() {
	path := flag.String("config", "perangkat.json", "berkas pengaturan perangkat")
	debug := flag.Bool("debug", false, "tampilkan log rinci")
	flag.Parse()
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	if err := run(*path); err != nil {
		slog.Error("pintu berhenti", "err", err)
		os.Exit(1)
	}
}

func run(path string) error {
	var fc fileConfig
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("membaca %s: %w", path, err)
	}
	if err := json.Unmarshal(b, &fc); err != nil {
		return fmt.Errorf("isi %s bukan JSON yang sah: %w", path, err)
	}
	if k := os.Getenv("PARKIR_TICKET_KEY"); k != "" {
		fc.TicketKey = k
	}
	if fc.Site == "" || fc.Device == "" {
		return errors.New("site dan device wajib diisi")
	}
	if fc.DB == "" {
		fc.DB = "pintu.db"
	}
	if fc.Panel.Listen == "" {
		fc.Panel.Listen = "127.0.0.1:8081"
	}
	if err := os.MkdirAll(filepath.Dir(fc.DB), 0o755); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := pintu.OpenStore(fc.DB)
	if err != nil {
		return err
	}
	defer st.Close()

	sim := fc.Hardware.Mode != "real"
	var gate perangkat.Gate
	var printer perangkat.Printer
	if sim {
		gate = &perangkat.SimGate{}
		printer = &perangkat.SimPrinter{Dir: fc.Hardware.SimTicketDir}
		slog.Info("mode simulasi: palang, printer, sensor dan pemindai ditiru di panel")
	} else {
		pulse := time.Duration(fc.Hardware.RelayPulseMs) * time.Millisecond
		g, err := perangkat.NewRelayGate(fc.Hardware.GateOpenPin, fc.Hardware.GateClosePin, pulse, fc.Hardware.RelayActiveLow)
		if err != nil {
			return err
		}
		gate = g
		if fc.Hardware.PrinterDevice != "" {
			printer = &perangkat.EscPosPrinter{Device: fc.Hardware.PrinterDevice}
		}
	}

	door, err := pintu.New(pintu.Options{Site: fc.Site, Device: fc.Device, TicketKey: []byte(fc.TicketKey),
		Store: st, Gate: gate, Printer: printer, AppVersion: version})
	if err != nil {
		return err
	}
	if fc.MQTT.URL != "" {
		l, err := pintu.DialMQTT(ctx, pintu.LinkOptions{
			URL: fc.MQTT.URL, Username: fc.MQTT.Username, Password: fc.MQTT.Password, CAFile: fc.MQTT.CAFile,
			Site: fc.Site, Device: fc.Device, OnConfig: door.HandleConfig,
		})
		if err != nil {
			return err
		}
		defer l.Close()
		door.SetLink(l)
	} else {
		slog.Warn("alamat MQTT kosong: pintu berjalan tanpa server")
	}
	go door.Run(ctx)

	if !sim {
		if err := watchHardware(ctx, door, fc); err != nil {
			return err
		}
	}

	panel := &pintu.Panel{Door: door, Sim: sim, TicketDir: fc.Hardware.SimTicketDir}
	srv := &http.Server{Addr: fc.Panel.Listen, Handler: panel.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	slog.Info("panel pintu siap", "alamat", "http://"+fc.Panel.Listen, "pintu", fc.Device, "versi", version)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// watchHardware menghubungkan sensor, tombol dan pemindai asli ke pintu.
func watchHardware(ctx context.Context, door *pintu.Door, fc fileConfig) error {
	hw := fc.Hardware
	debounce := 30 * time.Millisecond
	watch := func(p perangkat.Pin, fn func(bool)) error {
		if !p.Valid() {
			return nil
		}
		closeFn, err := perangkat.WatchInput(p, hw.SensorActiveLow, debounce, fn)
		if err != nil {
			return err
		}
		go func() { <-ctx.Done(); closeFn() }()
		return nil
	}
	if err := watch(hw.PresencePin, func(on bool) {
		door.Input(perangkat.Input{Kind: perangkat.InPresence, Value: on})
	}); err != nil {
		return err
	}
	if err := watch(hw.PassedPin, func(on bool) {
		// Kendaraan dianggap lewat saat sensor lewat kembali kosong.
		if !on {
			door.Input(perangkat.Input{Kind: perangkat.InPassed})
		}
	}); err != nil {
		return err
	}
	for vehicle, p := range map[string]perangkat.Pin{"car": hw.ButtonPins.Car, "motorcycle": hw.ButtonPins.Motorcycle} {
		v := vehicle
		if err := watch(p, func(on bool) {
			if on {
				door.Input(perangkat.Input{Kind: perangkat.InButton, Vehicle: v})
			}
		}); err != nil {
			return err
		}
	}
	if hw.ScannerDevice != "" {
		go perangkat.ReadScanner(ctx, hw.ScannerDevice, func(code string) {
			door.Input(perangkat.Input{Kind: perangkat.InScan, Code: code})
		})
	}
	return nil
}
