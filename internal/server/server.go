// Package server adalah server pusat: menerima event dari pintu, menghitung
// tarif saat checkout, menyimpan transaksi, dan mengirim config ke pintu.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eclipse/paho.golang/paho"

	"parkir/internal/konfig"
	"parkir/internal/pesan"
	"parkir/internal/tarif"
	"parkir/internal/tiket"
)

// Publisher mengirim pesan MQTT (diisi mqttx.Client).
type Publisher interface {
	Publish(ctx context.Context, topic string, payload []byte, retain bool, props *paho.PublishProperties) error
}

// Server memegang logika pusat.
type Server struct {
	Store *Store
	Keys  map[string][]byte // kunci tiket per lokasi
	Pub   Publisher
	Now   func() time.Time
	// Permintaan checkout yang lebih tua dari ini diabaikan (pintu sudah
	// menghitung sendiri). Bawaan 10 detik.
	StaleAfter time.Duration
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// ParseTopic memecah parkir/v1/{site}/dev/{device}/{leaf}.
func ParseTopic(topic string) (site, device, leaf string, ok bool) {
	p := strings.SplitN(topic, "/", 6)
	if len(p) != 6 || p[0] != "parkir" || p[1] != "v1" || p[3] != "dev" {
		return "", "", "", false
	}
	return p[2], p[4], p[5], true
}

// HandleMessage memproses satu pesan dari broker.
func (s *Server) HandleMessage(ctx context.Context, p *paho.Publish) {
	site, device, leaf, ok := ParseTopic(p.Topic)
	if !ok {
		return
	}
	now := s.now()
	switch leaf {
	case pesan.LeafEvent:
		s.handleEvent(site, device, p.Payload, now)
	case pesan.LeafReq:
		s.handleRequest(ctx, site, device, p, now)
	case pesan.LeafConfigAck:
		var a pesan.ConfigAck
		if json.Unmarshal(p.Payload, &a) == nil {
			_ = s.Store.SetAck(site, device, a, now)
			if a.Status != "applied" {
				slog.Warn("config ditolak pintu", "site", site, "pintu", device, "versi", a.Version, "alasan", a.Message)
			}
		}
	case pesan.LeafStatus:
		var st pesan.Status
		if json.Unmarshal(p.Payload, &st) == nil {
			_ = s.Store.SetStatus(site, device, st.Online, now)
		}
	case pesan.LeafHeartbeat:
		var h pesan.Heartbeat
		if json.Unmarshal(p.Payload, &h) == nil {
			_ = s.Store.SetHeartbeat(site, device, h, now)
		}
	}
}

func (s *Server) handleEvent(site, device string, raw []byte, now time.Time) {
	var ev pesan.Event
	if err := json.Unmarshal(raw, &ev); err != nil || ev.ID == "" {
		slog.Warn("event tidak terbaca", "site", site, "pintu", device)
		return
	}
	// Topik menentukan asal pesan, bukan isinya (setiap pintu hanya boleh
	// menulis ke topiknya sendiri di broker).
	ev.Site, ev.Device = site, device
	err := s.Store.SaveEvent(ev, raw, now)
	switch {
	case errors.Is(err, ErrDuplicate):
		slog.Debug("event ganda diabaikan", "id", ev.ID)
	case err != nil:
		slog.Error("menyimpan event gagal", "err", err, "id", ev.ID)
	default:
		if ev.Type == pesan.EventError {
			slog.Warn("pintu melaporkan masalah", "site", site, "pintu", device, "pesan", ev.Error)
		}
	}
}

func (s *Server) handleRequest(ctx context.Context, site, device string, p *paho.Publish, now time.Time) {
	var req pesan.Request
	if err := json.Unmarshal(p.Payload, &req); err != nil {
		return
	}
	stale := s.StaleAfter
	if stale == 0 {
		stale = 10 * time.Second
	}
	if now.Sub(req.At) > stale {
		return // pintu sudah berhenti menunggu
	}
	var resp pesan.Response
	switch req.Type {
	case pesan.ReqCheckout:
		resp = s.Checkout(site, req.Ticket, now)
	default:
		resp = pesan.Response{Status: pesan.CheckoutError, Message: "jenis permintaan tidak dikenal"}
	}
	resp.ID = req.ID
	topic := pesan.DeviceTopic(site, device, pesan.LeafRes)
	var props *paho.PublishProperties
	if p.Properties != nil && p.Properties.ResponseTopic != "" {
		topic = p.Properties.ResponseTopic
		props = &paho.PublishProperties{CorrelationData: p.Properties.CorrelationData}
	}
	b, _ := json.Marshal(resp)
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.Pub.Publish(cctx, topic, b, false, props); err != nil {
		slog.Warn("jawaban checkout gagal dikirim", "err", err)
	}
}

// Checkout memeriksa tiket dan menghitung tarif. Sesi baru ditutup saat
// event keluar (setelah bayar) diterima.
func (s *Server) Checkout(site, code string, now time.Time) pesan.Response {
	key := s.Keys[site]
	if len(key) == 0 {
		return pesan.Response{Status: pesan.CheckoutError, Message: "kunci tiket lokasi ini belum diatur di server"}
	}
	t, err := tiket.Verify(code, key)
	if err != nil {
		return pesan.Response{Status: pesan.CheckoutInvalid, Message: err.Error()}
	}
	sess, err := s.Store.GetSession(t.SessionID)
	if err != nil {
		return pesan.Response{Status: pesan.CheckoutError, Message: "database: " + err.Error()}
	}
	if sess != nil && sess.Status == "closed" {
		return pesan.Response{Status: pesan.CheckoutUsed, ClosedAt: sess.ExitAt,
			Message: fmt.Sprintf("tiket sudah keluar di %s pukul %s", sess.ExitGate, sess.ExitAt.Format("15:04"))}
	}
	prof, err := s.Store.Tariff(t.TariffID, t.TariffVersion)
	if err != nil || prof == nil {
		return pesan.Response{Status: pesan.CheckoutError, Message: fmt.Sprintf("tarif %s versi %d tidak ada di server", t.TariffID, t.TariffVersion)}
	}
	res, err := prof.Calculate(tarif.Public, t.Vehicle, t.EntryTime(), now)
	if err != nil {
		return pesan.Response{Status: pesan.CheckoutError, Message: err.Error()}
	}
	return pesan.Response{Status: pesan.CheckoutOK, Amount: res.Amount, ExitAt: now, Note: res.Note}
}

// --- pengaturan dari admin ---

// DoorRequest adalah isian admin untuk config satu pintu. Versi, site,
// device dan isi profil tarif diisi server.
type DoorRequest struct {
	Role            string            `json:"role"`
	VehicleTypes    []string          `json:"vehicle_types"`
	EntryMethods    []string          `json:"entry_methods,omitempty"`
	ExitMethods     []string          `json:"exit_methods,omitempty"`
	PaymentMethods  []string          `json:"payment_methods,omitempty"`
	ANPR            string            `json:"anpr"`
	TariffProfileID string            `json:"tariff_profile_id"`
	Display         konfig.Display    `json:"display"`
	Gate            konfig.GateTiming `json:"gate"`
}

// SetDoor membuat config baru untuk satu pintu, memeriksanya, menyimpannya
// dan mengirimnya ke pintu (retained, jadi pintu yang sedang offline
// menerimanya saat tersambung).
func (s *Server) SetDoor(ctx context.Context, site, device string, r DoorRequest) (konfig.Door, error) {
	prof, err := s.Store.Tariff(r.TariffProfileID, 0)
	if err != nil {
		return konfig.Door{}, err
	}
	if prof == nil {
		return konfig.Door{}, fmt.Errorf("profil tarif %q belum ada", r.TariffProfileID)
	}
	if r.ANPR == "" {
		r.ANPR = "off"
	}
	c := konfig.Door{Version: s.Store.NextConfigVersion(site, device), Site: site, Device: device, Role: r.Role,
		VehicleTypes: r.VehicleTypes, EntryMethods: r.EntryMethods, ExitMethods: r.ExitMethods,
		PaymentMethods: r.PaymentMethods, ANPR: r.ANPR, Tariff: *prof, Display: r.Display, Gate: r.Gate}
	if err := c.Validate(); err != nil {
		return c, err
	}
	if err := s.Store.SaveConfig(c); err != nil {
		return c, err
	}
	s.publishConfig(ctx, c)
	return c, nil
}

// SetTariff menyimpan profil tarif sebagai versi baru, lalu mengirim config
// baru ke semua pintu yang memakai profil itu. Kendaraan yang sudah di dalam
// tetap memakai versi saat masuk.
func (s *Server) SetTariff(ctx context.Context, p tarif.Profile) (tarif.Profile, error) {
	saved, err := s.Store.SaveTariff(p, s.now())
	if err != nil {
		return saved, err
	}
	devs, err := s.Store.Devices()
	if err != nil {
		return saved, err
	}
	for _, d := range devs {
		if d.Config == nil || d.Config.Tariff.ID != saved.ID {
			continue
		}
		c := *d.Config
		c.Version = s.Store.NextConfigVersion(c.Site, c.Device)
		c.Tariff = saved
		if err := c.Validate(); err != nil {
			slog.Warn("config pintu tidak diperbarui karena tarif baru tidak cocok", "pintu", c.Device, "err", err)
			continue
		}
		if err := s.Store.SaveConfig(c); err != nil {
			return saved, err
		}
		s.publishConfig(ctx, c)
	}
	return saved, nil
}

// PublishAllConfigs mengirim ulang semua config (dipanggil setiap server
// tersambung ke broker).
func (s *Server) PublishAllConfigs(ctx context.Context) {
	devs, err := s.Store.Devices()
	if err != nil {
		slog.Error("membaca daftar pintu gagal", "err", err)
		return
	}
	for _, d := range devs {
		if d.Config != nil {
			s.publishConfig(ctx, *d.Config)
		}
	}
}

func (s *Server) publishConfig(ctx context.Context, c konfig.Door) {
	if s.Pub == nil {
		return
	}
	b, _ := json.Marshal(c)
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.Pub.Publish(cctx, pesan.DeviceTopic(c.Site, c.Device, pesan.LeafConfig), b, true, nil); err != nil {
		slog.Warn("config belum terkirim, akan dikirim ulang saat tersambung", "pintu", c.Device, "err", err)
		return
	}
	slog.Info("config dikirim", "site", c.Site, "pintu", c.Device, "versi", c.Version)
}
