package mqttx

import (
	"log/slog"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
)

// Broker adalah broker MQTT kecil di dalam program server, hanya untuk
// mencoba di laptop. Di VPS pakai Mosquitto dengan TLS dan akun per pintu
// (contohnya ada di folder contoh/mosquitto).
type Broker struct {
	srv *mqtt.Server
}

// StartBroker menjalankan broker tanpa sandi di alamat addr, misalnya ":1883".
func StartBroker(addr string) (*Broker, error) {
	srv := mqtt.New(&mqtt.Options{InlineClient: false, Logger: slog.New(slog.DiscardHandler)})
	if err := srv.AddHook(new(auth.AllowHook), nil); err != nil {
		return nil, err
	}
	if err := srv.AddListener(listeners.NewTCP(listeners.Config{ID: "tcp", Address: addr})); err != nil {
		return nil, err
	}
	go func() {
		if err := srv.Serve(); err != nil {
			slog.Error("broker berhenti", "err", err)
		}
	}()
	slog.Info("broker MQTT bawaan berjalan (khusus uji coba, tanpa sandi)", "alamat", addr)
	return &Broker{srv: srv}, nil
}

// Close menghentikan broker.
func (b *Broker) Close() error { return b.srv.Close() }
