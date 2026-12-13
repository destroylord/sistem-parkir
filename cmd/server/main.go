// Program server pusat (dipasang di VPS).
//
//	server -config server.json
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
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eclipse/paho.golang/paho"

	"parkir/internal/mqttx"
	"parkir/internal/pesan"
	"parkir/internal/server"
	"parkir/internal/tarif"
)

type fileConfig struct {
	DB         string `json:"db"`
	HTTPListen string `json:"http_listen"`
	AdminToken string `json:"admin_token"`
	// Broker bawaan untuk uji coba di laptop, misalnya ":1883".
	// Kosongkan di VPS dan pakai Mosquitto.
	EmbeddedBroker string `json:"embedded_broker"`
	MQTT           struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
		CAFile   string `json:"ca_file"`
	} `json:"mqtt"`
	Sites map[string]struct {
		TicketKey string `json:"ticket_key"`
	} `json:"sites"`
	// Seed: tarif dan config pintu awal, dipakai hanya jika database masih kosong.
	Seed string `json:"seed"`
}

type seedFile struct {
	Tariffs []tarif.Profile `json:"tariffs"`
	Doors   []struct {
		Site   string `json:"site"`
		Device string `json:"device"`
		server.DoorRequest
	} `json:"doors"`
}

// lazyPub meneruskan ke klien MQTT setelah klien siap.
type lazyPub struct{ c atomic.Pointer[mqttx.Client] }

func (l *lazyPub) Publish(ctx context.Context, topic string, payload []byte, retain bool, props *paho.PublishProperties) error {
	c := l.c.Load()
	if c == nil {
		return mqttx.ErrOffline
	}
	return c.Publish(ctx, topic, payload, retain, props)
}

func main() {
	path := flag.String("config", "server.json", "berkas pengaturan server")
	debug := flag.Bool("debug", false, "tampilkan log rinci")
	flag.Parse()
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	if err := run(*path); err != nil {
		slog.Error("server berhenti", "err", err)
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
	if t := os.Getenv("PARKIR_ADMIN_TOKEN"); t != "" {
		fc.AdminToken = t
	}
	if len(fc.AdminToken) < 12 {
		return errors.New("admin_token wajib diisi, minimal 12 karakter")
	}
	if fc.DB == "" {
		fc.DB = "server.db"
	}
	if fc.HTTPListen == "" {
		fc.HTTPListen = "127.0.0.1:8080"
	}
	keys := map[string][]byte{}
	for site, s := range fc.Sites {
		if len(s.TicketKey) < 16 {
			return fmt.Errorf("ticket_key lokasi %s minimal 16 karakter", site)
		}
		keys[site] = []byte(s.TicketKey)
	}
	if err := os.MkdirAll(filepath.Dir(fc.DB), 0o755); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if fc.EmbeddedBroker != "" {
		br, err := mqttx.StartBroker(fc.EmbeddedBroker)
		if err != nil {
			return err
		}
		defer br.Close()
	}

	st, err := server.OpenStore(fc.DB)
	if err != nil {
		return err
	}
	defer st.Close()

	pub := &lazyPub{}
	srv := &server.Server{Store: st, Keys: keys, Pub: pub}

	if fc.Seed != "" {
		if err := seed(ctx, srv, fc.Seed); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
	}

	client, err := mqttx.Connect(ctx, mqttx.Options{
		URL: fc.MQTT.URL, ClientID: "parkir-server", Username: fc.MQTT.Username, Password: fc.MQTT.Password,
		CAFile: fc.MQTT.CAFile,
		// Sesi disimpan broker 7 hari: event dari pintu tidak hilang
		// walaupun server sedang mati atau diperbarui.
		CleanStart: false, SessionExpiry: 7 * 24 * 3600,
		Subs: []paho.SubscribeOptions{
			{Topic: pesan.SubAllEvents, QoS: 1},
			{Topic: pesan.SubAllReq, QoS: 1},
			{Topic: pesan.SubAllConfigAck, QoS: 1},
			{Topic: pesan.SubAllStatus, QoS: 1},
			{Topic: pesan.SubAllHeartbeat, QoS: 0},
		},
		Will:    server.StatusWill(),
		Handler: func(p *paho.Publish) { srv.HandleMessage(ctx, p) },
		OnUp: func() {
			srv.PublishAllConfigs(ctx)
			srv.Announce(ctx, true)
		},
	})
	if err != nil {
		return err
	}
	pub.c.Store(client)
	defer func() {
		srv.Announce(context.Background(), false)
		client.Close()
	}()

	h := &server.HTTP{S: srv, Token: fc.AdminToken, Location: time.FixedZone("WIB", 7*3600)}
	hs := &http.Server{Addr: fc.HTTPListen, Handler: h.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = hs.Shutdown(c)
	}()
	slog.Info("server siap", "halaman", "http://"+fc.HTTPListen, "mqtt", fc.MQTT.URL)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// seed mengisi tarif dan config pintu awal jika database masih kosong.
func seed(ctx context.Context, srv *server.Server, path string) error {
	existing, err := srv.Store.LatestTariffs()
	if err != nil {
		return err
	}
	devs, err := srv.Store.Devices()
	if err != nil {
		return err
	}
	if len(existing) > 0 || len(devs) > 0 {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var sf seedFile
	if err := json.Unmarshal(b, &sf); err != nil {
		return err
	}
	for _, p := range sf.Tariffs {
		saved, err := srv.SetTariff(ctx, p)
		if err != nil {
			return fmt.Errorf("tarif %s: %w", p.ID, err)
		}
		slog.Info("tarif awal disimpan", "id", saved.ID, "versi", saved.Version)
	}
	for _, d := range sf.Doors {
		if _, err := srv.SetDoor(ctx, d.Site, d.Device, d.DoorRequest); err != nil {
			return fmt.Errorf("pintu %s: %w", d.Device, err)
		}
		slog.Info("config pintu awal disimpan", "site", d.Site, "pintu", d.Device)
	}
	return nil
}
