// Program agen pintu. Satu program untuk semua pintu; perannya (masuk atau
// keluar) dikirim server lewat config.
//
//	pintu -config /etc/parkir/pintu.json
//
// Jika berkas config belum ada, program membuka wizard setup di browser
// (bawaan di port 8081 jaringan lokal, dengan kode setup yang tampil di
// layar), menyimpan config, lalu langsung berjalan. Tambahkan -setup untuk
// membuka wizard lagi walau config sudah ada.
package main

import (
	"context"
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

	"parkir/internal/konfig"
	"parkir/internal/perangkat"
	"parkir/internal/pintu"
	"parkir/internal/setup"
)

// version diisi saat build: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	path := flag.String("config", "perangkat.json", "berkas pengaturan perangkat")
	debug := flag.Bool("debug", false, "tampilkan log rinci")
	forceSetup := flag.Bool("setup", false, "buka wizard setup walau config sudah ada")
	setupListen := flag.String("setup-listen", ":8081", "alamat wizard setup (bawaan: semua jaringan, port 8081)")
	flag.Parse()
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	if err := start(*path, *forceSetup, *setupListen); err != nil {
		slog.Error("pintu berhenti", "err", err)
		os.Exit(1)
	}
}

// start membaca config, atau membuka wizard setup jika config belum ada,
// lalu menjalankan pintu.
func start(path string, forceSetup bool, setupListen string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fc, err := konfig.LoadLocal(path)
	missing := errors.Is(err, os.ErrNotExist)
	switch {
	case missing || forceSetup:
		var existing *konfig.Local
		if !missing {
			if err != nil {
				return fmt.Errorf("%w (perbaiki atau hapus berkasnya, lalu jalankan lagi untuk membuka wizard)", err)
			}
			existing = &fc
		}
		fc, err = setup.Run(ctx, setupListen, setup.Options{ConfigPath: path, Existing: existing})
		if errors.Is(err, context.Canceled) {
			slog.Info("wizard setup dihentikan sebelum config tersimpan")
			return nil
		}
		if err != nil {
			return err
		}
	case err != nil:
		return err
	}
	return run(ctx, fc)
}

func run(ctx context.Context, fc konfig.Local) error {
	if k := os.Getenv("PARKIR_TICKET_KEY"); k != "" {
		fc.TicketKey = k
	}
	fc.ApplyDefaults()
	if err := fc.Validate(); err != nil {
		return fmt.Errorf("config pintu belum benar: %w (jalankan dengan -setup untuk memperbaikinya)", err)
	}
	if err := os.MkdirAll(filepath.Dir(fc.DB), 0o755); err != nil {
		return err
	}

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
func watchHardware(ctx context.Context, door *pintu.Door, fc konfig.Local) error {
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
