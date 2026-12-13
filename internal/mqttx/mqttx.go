// Package mqttx membungkus klien MQTT 5 (paho.golang/autopaho) yang dipakai
// pintu dan server, plus broker bawaan untuk mencoba di laptop.
package mqttx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"
)

// Options mengatur koneksi.
type Options struct {
	URL      string // mqtt://host:1883 atau tls://host:8883
	ClientID string
	Username string
	Password string
	CAFile   string // sertifikat CA untuk TLS (kosong = CA sistem)

	// Server memakai CleanStart=false dan SessionExpiry panjang supaya
	// broker menyimpan event selama server mati.
	CleanStart    bool
	SessionExpiry uint32

	Will *paho.WillMessage
	Subs []paho.SubscribeOptions

	// Handler dipanggil untuk setiap pesan masuk. PUBACK dikirim setelah
	// Handler selesai.
	Handler func(p *paho.Publish)
	// OnUp dipanggil setiap kali tersambung (setelah langganan).
	OnUp func()
	// OnDown dipanggil saat koneksi putus.
	OnDown func()
	// OnConnectError dipanggil setiap kali percobaan menyambung gagal.
	OnConnectError func(err error)
}

// Client adalah koneksi MQTT yang tersambung ulang sendiri.
type Client struct {
	cm     *autopaho.ConnectionManager
	online atomic.Bool
}

// Connect mulai menyambung di belakang layar dan langsung kembali.
func Connect(ctx context.Context, o Options) (*Client, error) {
	u, err := url.Parse(o.URL)
	if err != nil {
		return nil, fmt.Errorf("alamat MQTT salah: %w", err)
	}
	c := &Client{}
	cfg := autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{u},
		KeepAlive:                     20,
		CleanStartOnInitialConnection: o.CleanStart,
		SessionExpiryInterval:         o.SessionExpiry,
		ReconnectBackoff:              func(int) time.Duration { return 2 * time.Second },
		ConnectTimeout:                5 * time.Second,
		ConnectUsername:               o.Username,
		ConnectPassword:               []byte(o.Password),
		WillMessage:                   o.Will,
		OnConnectionUp: func(cm *autopaho.ConnectionManager, _ *paho.Connack) {
			if len(o.Subs) > 0 {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := cm.Subscribe(ctx, &paho.Subscribe{Subscriptions: o.Subs}); err != nil {
					slog.Warn("langganan MQTT gagal", "err", err)
				}
			}
			c.online.Store(true)
			slog.Info("MQTT tersambung", "broker", o.URL)
			if o.OnUp != nil {
				go o.OnUp()
			}
		},
		OnConnectionDown: func() bool {
			c.online.Store(false)
			slog.Warn("MQTT terputus, mencoba menyambung lagi")
			if o.OnDown != nil {
				go o.OnDown()
			}
			return true
		},
		OnConnectError: func(err error) {
			slog.Debug("MQTT belum tersambung", "err", err)
			if o.OnConnectError != nil {
				o.OnConnectError(err)
			}
		},
		ClientConfig: paho.ClientConfig{
			ClientID: o.ClientID,
		},
	}
	if u.Scheme == "tls" || u.Scheme == "ssl" || u.Scheme == "mqtts" {
		tc := &tls.Config{MinVersion: tls.VersionTLS12}
		if o.CAFile != "" {
			pem, err := os.ReadFile(o.CAFile)
			if err != nil {
				return nil, fmt.Errorf("berkas CA: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, errors.New("berkas CA tidak berisi sertifikat")
			}
			tc.RootCAs = pool
		}
		cfg.TlsCfg = tc
	}
	if o.Handler != nil {
		h := o.Handler
		cfg.ClientConfig.OnPublishReceived = []func(paho.PublishReceived) (bool, error){
			func(pr paho.PublishReceived) (bool, error) {
				h(pr.Packet)
				return true, nil
			},
		}
	}
	cm, err := autopaho.NewConnection(ctx, cfg)
	if err != nil {
		return nil, err
	}
	c.cm = cm
	return c, nil
}

// Online bernilai true jika sedang tersambung ke broker.
func (c *Client) Online() bool { return c.online.Load() }

// ErrOffline dikembalikan saat mengirim tanpa koneksi.
var ErrOffline = errors.New("tidak tersambung ke server")

// Publish mengirim pesan QoS 1 dan menunggu konfirmasi broker.
func (c *Client) Publish(ctx context.Context, topic string, payload []byte, retain bool, props *paho.PublishProperties) error {
	if !c.Online() {
		return ErrOffline
	}
	_, err := c.cm.Publish(ctx, &paho.Publish{QoS: 1, Topic: topic, Payload: payload, Retain: retain, Properties: props})
	if errors.Is(err, autopaho.ConnectionDownError) {
		return ErrOffline
	}
	return err
}

// AwaitConnection menunggu sampai tersambung.
func (c *Client) AwaitConnection(ctx context.Context) error { return c.cm.AwaitConnection(ctx) }

// Close memutus koneksi dengan rapi.
func (c *Client) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.cm.Disconnect(ctx)
}

// Probe mencoba satu kali menyambung ke broker dengan akun dan sertifikat
// yang diberikan, lalu memutusnya. Dipakai wizard setup untuk "Tes
// sambungan". Mengembalikan nil jika broker menerima akun tersebut.
func Probe(ctx context.Context, o Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 1)
	o.OnUp, o.OnDown, o.Handler, o.Subs, o.Will = nil, nil, nil, nil, nil
	o.CleanStart = true
	o.OnConnectError = func(err error) {
		select {
		case errc <- err:
		default:
		}
	}
	c, err := Connect(ctx, o)
	if err != nil {
		return err
	}
	defer c.Close()
	up := make(chan error, 1)
	go func() { up <- c.AwaitConnection(ctx) }()
	select {
	case err := <-errc:
		return err
	case err := <-up:
		return err
	}
}
