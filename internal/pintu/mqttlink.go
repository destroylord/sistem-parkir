package pintu

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/paho"

	"parkir/internal/mqttx"
	"parkir/internal/pesan"
)

// MQTTLink menghubungkan pintu ke server lewat broker MQTT.
type MQTTLink struct {
	c      *mqttx.Client
	site   string
	device string

	serverUp atomic.Bool // server pusat mengumumkan dirinya online

	mu      sync.Mutex
	waiting map[string]chan pesan.Response
}

// LinkOptions mengatur koneksi pintu.
type LinkOptions struct {
	URL      string
	Username string
	Password string
	CAFile   string
	Site     string
	Device   string
	// OnConfig dipanggil saat config dari server datang.
	OnConfig func(payload []byte)
}

// DialMQTT mulai menyambung ke broker. Fungsi ini langsung kembali;
// pintu tetap bisa bekerja selama belum tersambung.
func DialMQTT(ctx context.Context, o LinkOptions) (*MQTTLink, error) {
	l := &MQTTLink{site: o.Site, device: o.Device, waiting: map[string]chan pesan.Response{}}
	topic := func(leaf string) string { return pesan.DeviceTopic(o.Site, o.Device, leaf) }
	offline, _ := json.Marshal(pesan.Status{Online: false})
	ready := make(chan struct{})
	c, err := mqttx.Connect(ctx, mqttx.Options{
		URL: o.URL, ClientID: "pintu-" + o.Site + "-" + o.Device,
		Username: o.Username, Password: o.Password, CAFile: o.CAFile,
		CleanStart: true,
		Will:       &paho.WillMessage{Topic: topic(pesan.LeafStatus), Payload: offline, QoS: 1, Retain: true},
		Subs: []paho.SubscribeOptions{
			{Topic: topic(pesan.LeafConfig), QoS: 1},
			{Topic: topic(pesan.LeafRes), QoS: 1},
			{Topic: pesan.ServerStatus, QoS: 1},
		},
		Handler: func(p *paho.Publish) {
			switch {
			case p.Topic == pesan.ServerStatus:
				var st pesan.Status
				_ = json.Unmarshal(p.Payload, &st)
				l.serverUp.Store(st.Online)
			case p.Topic == topic(pesan.LeafConfig):
				if o.OnConfig != nil && len(p.Payload) > 0 {
					o.OnConfig(p.Payload)
				}
			case strings.HasSuffix(p.Topic, "/"+pesan.LeafRes):
				var r pesan.Response
				if err := json.Unmarshal(p.Payload, &r); err != nil {
					slog.Warn("jawaban server tidak terbaca", "err", err)
					return
				}
				l.deliver(r)
			}
		},
		OnDown: func() { l.serverUp.Store(false) },
		OnUp: func() {
			<-ready
			b, _ := json.Marshal(pesan.Status{Online: true, At: time.Now()})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = l.c.Publish(ctx, topic(pesan.LeafStatus), b, true, nil)
		},
	})
	if err != nil {
		return nil, err
	}
	l.c = c
	close(ready)
	return l, nil
}

func (l *MQTTLink) deliver(r pesan.Response) {
	l.mu.Lock()
	ch := l.waiting[r.ID]
	delete(l.waiting, r.ID)
	l.mu.Unlock()
	if ch != nil {
		ch <- r
	}
}

// Online bernilai true jika tersambung ke broker dan server pusat sedang
// online. Selama server mati, pintu menghitung sendiri dan menyimpan data
// di antrean.
func (l *MQTTLink) Online() bool { return l.c != nil && l.c.Online() && l.serverUp.Load() }

// Publish mengirim pesan QoS 1.
func (l *MQTTLink) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	return l.c.Publish(ctx, topic, payload, retain, nil)
}

// Checkout meminta server menghitung tarif, dengan batas waktu dari ctx.
func (l *MQTTLink) Checkout(ctx context.Context, req pesan.Request) (pesan.Response, error) {
	ch := make(chan pesan.Response, 1)
	l.mu.Lock()
	l.waiting[req.ID] = ch
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.waiting, req.ID)
		l.mu.Unlock()
	}()
	b, _ := json.Marshal(req)
	props := &paho.PublishProperties{
		ResponseTopic:   pesan.DeviceTopic(l.site, l.device, pesan.LeafRes),
		CorrelationData: []byte(req.ID),
	}
	if err := l.c.Publish(ctx, pesan.DeviceTopic(l.site, l.device, pesan.LeafReq), b, false, props); err != nil {
		return pesan.Response{}, err
	}
	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		return pesan.Response{}, ctx.Err()
	}
}

// Close memutus koneksi.
func (l *MQTTLink) Close() { l.c.Close() }
