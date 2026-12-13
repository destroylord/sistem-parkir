// Package pintu adalah pengendali satu pintu parkir. Program yang sama
// dipakai di pintu masuk dan pintu keluar; perannya ditentukan config dari
// server.
package pintu

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"parkir/internal/konfig"
	"parkir/internal/perangkat"
	"parkir/internal/pesan"
	"parkir/internal/tarif"
	"parkir/internal/tiket"
)

// Link adalah jalur ke server. Implementasinya MQTT (MQTTLink); tes
// memakai versi palsu supaya bisa meniru internet putus.
type Link interface {
	Online() bool
	Publish(ctx context.Context, topic string, payload []byte, retain bool) error
	Checkout(ctx context.Context, req pesan.Request) (pesan.Response, error)
}

// Tahap pintu.
const (
	PhaseNoConfig        = "no_config"        // belum pernah menerima config
	PhaseIdle            = "idle"             // tidak ada kendaraan
	PhaseReady           = "ready"            // kendaraan di depan palang
	PhaseGateOpen        = "gate_open"        // palang terbuka, menunggu kendaraan lewat
	PhaseAwaitingPayment = "awaiting_payment" // pintu keluar: menunggu bayar
)

// Aksi operator di pintu keluar.
const (
	OpCash   = "cash"   // uang tunai sudah diterima
	OpLost   = "lost"   // tiket hilang
	OpCancel = "cancel" // batalkan transaksi yang sedang berjalan
)

// Options untuk membuat pintu.
type Options struct {
	Site       string
	Device     string
	TicketKey  []byte
	Store      *Store
	Gate       perangkat.Gate
	Printer    perangkat.Printer // wajib di pintu masuk
	Link       Link              // boleh nil (selalu offline)
	Now        func() time.Time
	AppVersion string
	// Batas waktu menunggu jawaban server saat checkout (bawaan 3 detik).
	CheckoutTimeout time.Duration
	// Jeda pengiriman ulang antrean (bawaan 2 detik, negatif = tidak
	// mengirim sendiri, dipakai tes).
	FlushInterval time.Duration
	// Jarak heartbeat (bawaan 30 detik, 0 = bawaan, negatif = mati).
	HeartbeatInterval time.Duration
}

// Pending adalah transaksi keluar yang sedang menunggu bayar.
type Pending struct {
	SessionID     string    `json:"session_id"`
	Vehicle       string    `json:"vehicle"`
	VehicleLabel  string    `json:"vehicle_label"`
	EntryGate     string    `json:"entry_gate"`
	EntryAt       time.Time `json:"entry_at"`
	ExitAt        time.Time `json:"exit_at"`
	Duration      string    `json:"duration"`
	Amount        int64     `json:"amount"`
	AmountText    string    `json:"amount_text"`
	Note          string    `json:"note,omitempty"`
	CalcOffline   bool      `json:"calc_offline"`
	Lost          bool      `json:"lost"`
	TariffID      string    `json:"tariff_id"`
	TariffVersion int       `json:"tariff_version"`
}

// Activity adalah catatan singkat untuk panel.
type Activity struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// State adalah keadaan pintu untuk layar dan panel.
type State struct {
	Site          string     `json:"site"`
	Device        string     `json:"device"`
	Role          string     `json:"role"`
	Phase         string     `json:"phase"`
	Message       string     `json:"message"` // teks layar pelanggan
	Presence      bool       `json:"presence"`
	GateOpen      bool       `json:"gate_open"`
	Online        bool       `json:"online"`
	ConfigVersion int        `json:"config_version"`
	VehicleTypes  []string   `json:"vehicle_types"`
	QueueLength   int        `json:"queue_length"`
	Pending       *Pending   `json:"pending,omitempty"`
	LastTicket    string     `json:"last_ticket,omitempty"`
	Recent        []Activity `json:"recent"`
}

// Door adalah pengendali satu pintu.
type Door struct {
	o   Options
	cfg *konfig.Door

	in    chan any
	flush chan struct{}

	// Hanya diubah di goroutine Run.
	phase    string
	presence bool
	gateOpen bool
	gateGen  int
	pending  *Pending
	pendCfg  *konfig.Door
	lastQR   string
	message  string // teks layar sesuai tahap
	notice   string // pesan khusus (misalnya tiket ditolak), hilang saat tahap berubah
	recent   []Activity

	mu   sync.Mutex
	snap State

	flushMu sync.Mutex // hanya satu pengiriman antrean dalam satu waktu
}

type opCmd struct {
	action  string
	vehicle string
	reply   chan error
}

type cfgMsg struct{ payload []byte }

type gateTimeout struct{ gen int }

// New membuat pintu dan memuat config terakhir dari database.
func New(o Options) (*Door, error) {
	if o.Store == nil || o.Gate == nil {
		return nil, errors.New("store dan gate wajib diisi")
	}
	if len(o.TicketKey) < 16 {
		return nil, errors.New("kunci tiket minimal 16 karakter")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.CheckoutTimeout <= 0 {
		o.CheckoutTimeout = 3 * time.Second
	}
	if o.FlushInterval == 0 {
		o.FlushInterval = 2 * time.Second
	}
	if o.HeartbeatInterval == 0 {
		o.HeartbeatInterval = 30 * time.Second
	}
	d := &Door{o: o, in: make(chan any, 64), flush: make(chan struct{}, 1), phase: PhaseNoConfig}
	cfg, err := o.Store.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("memuat config lokal: %w", err)
	}
	if cfg != nil {
		d.cfg = cfg
		d.phase = PhaseIdle
	}
	d.setMessage()
	d.publishState()
	return d, nil
}

// SetLink memasang jalur ke server. Panggil sebelum Run.
func (d *Door) SetLink(l Link) { d.o.Link = l }

// --- masukan dari luar (aman dipanggil dari goroutine mana pun) ---

// Input meneruskan kejadian dari perangkat.
func (d *Door) Input(in perangkat.Input) { d.in <- in }

// HandleConfig meneruskan config dari server.
func (d *Door) HandleConfig(payload []byte) { d.in <- cfgMsg{payload} }

// Operator menjalankan aksi operator dan menunggu hasilnya.
func (d *Door) Operator(ctx context.Context, action, vehicle string) error {
	c := opCmd{action: action, vehicle: vehicle, reply: make(chan error, 1)}
	select {
	case d.in <- c:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-c.reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// State mengembalikan salinan keadaan terakhir.
func (d *Door) State() State {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.snap
	s.Recent = append([]Activity(nil), d.snap.Recent...)
	if d.o.Link != nil {
		s.Online = d.o.Link.Online()
	}
	return s
}

// Run menjalankan pintu sampai ctx selesai.
func (d *Door) Run(ctx context.Context) {
	if d.o.FlushInterval > 0 {
		go d.flushLoop(ctx)
	}
	if d.o.HeartbeatInterval > 0 {
		go d.heartbeatLoop(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-d.in:
			d.handle(ctx, ev)
			d.publishState()
		}
	}
}

func (d *Door) handle(ctx context.Context, ev any) {
	switch e := ev.(type) {
	case perangkat.Input:
		d.handleInput(ctx, e)
	case opCmd:
		e.reply <- d.handleOperator(e)
	case cfgMsg:
		d.handleConfig(e.payload)
	case gateTimeout:
		if e.gen == d.gateGen && d.gateOpen {
			d.log("Palang ditutup otomatis karena kendaraan tidak lewat")
			d.closeGate("batas waktu")
		}
	}
}

func (d *Door) role() string {
	if d.cfg == nil {
		return ""
	}
	return d.cfg.Role
}

func (d *Door) handleInput(ctx context.Context, in perangkat.Input) {
	switch in.Kind {
	case perangkat.InPresence:
		d.presence = in.Value
		if d.cfg == nil {
			return
		}
		if in.Value && d.phase == PhaseIdle {
			d.phase = PhaseReady
		} else if !in.Value && d.phase == PhaseReady {
			d.phase = PhaseIdle
			d.notice = ""
		}
		d.setMessage()
	case perangkat.InPassed:
		if d.gateOpen {
			d.closeGate("kendaraan lewat")
		}
		d.presence = false
		if d.phase == PhaseReady {
			d.phase = PhaseIdle
			d.setMessage()
		}
	case perangkat.InButton:
		if d.role() != konfig.RoleEntry {
			return
		}
		d.handleTicketButton(in.Vehicle)
	case perangkat.InScan:
		if d.role() != konfig.RoleExit {
			return
		}
		d.handleScan(ctx, in.Code)
	}
}

// --- pintu masuk ---

func (d *Door) handleTicketButton(vehicle string) {
	if d.phase != PhaseReady {
		d.log("Tombol tiket ditekan tanpa kendaraan di depan palang, diabaikan")
		return
	}
	if vehicle == "" && len(d.cfg.VehicleTypes) == 1 {
		vehicle = d.cfg.VehicleTypes[0]
	}
	if !konfig.Has(d.cfg.VehicleTypes, vehicle) {
		d.log(fmt.Sprintf("Tombol tiket %s tidak berlaku di pintu ini", VehicleLabel(vehicle)))
		return
	}
	if d.o.Printer == nil {
		d.fail("Printer tiket belum dipasang")
		return
	}
	now := d.o.Now()
	t := tiket.Ticket{
		SessionID: tiket.NewSessionID(now), EntryUnix: now.Unix(), Gate: d.o.Device,
		Vehicle: vehicle, TariffID: d.cfg.Tariff.ID, TariffVersion: d.cfg.Tariff.Version,
	}
	code, err := tiket.Sign(t, d.o.TicketKey)
	if err != nil {
		d.fail("Gagal membuat tiket: " + err.Error())
		return
	}
	err = d.o.Printer.PrintTicket(perangkat.TicketPrint{
		SiteName: d.cfg.Display.SiteName, Gate: d.o.Device, SessionID: t.SessionID,
		EntryAt: time.Unix(t.EntryUnix, 0), Vehicle: VehicleLabel(vehicle), QR: code,
		Footer: d.cfg.Display.TicketFooter,
	})
	if err != nil {
		d.notice = "Maaf, printer tiket bermasalah. Silakan hubungi petugas."
		d.fail("Printer gagal mencetak: " + err.Error())
		return
	}
	ev := d.newEvent(pesan.EventEntry)
	ev.At = now
	ev.Entry = &pesan.Entry{SessionID: t.SessionID, EntryAt: time.Unix(t.EntryUnix, 0), Vehicle: vehicle,
		TariffID: t.TariffID, TariffVersion: t.TariffVersion, Method: konfig.MethodQRTicket}
	if err := d.o.Store.SaveEntry(t.SessionID, time.Unix(t.EntryUnix, 0), vehicle, t.TariffID, t.TariffVersion, d.eventMsg(ev)); err != nil {
		// Tiket sudah tercetak dan bisa diperiksa sendiri di pintu keluar,
		// jadi kendaraan tetap dilayani. Kesalahan dicatat.
		slog.Error("menyimpan sesi masuk gagal", "err", err)
	}
	d.nudgeFlush()
	d.lastQR = code
	d.log(fmt.Sprintf("Tiket %s dicetak untuk %s", t.SessionID, VehicleLabel(vehicle)))
	d.openGate("tiket dicetak")
}

// --- pintu keluar ---

func (d *Door) handleScan(ctx context.Context, code string) {
	switch d.phase {
	case PhaseAwaitingPayment, PhaseGateOpen:
		d.log("Tiket dipindai saat transaksi sebelumnya belum selesai, diabaikan")
		return
	case PhaseNoConfig:
		return
	}
	t, err := tiket.Verify(code, d.o.TicketKey)
	if err != nil {
		d.notice = "Tiket tidak sah. Silakan hubungi petugas."
		d.log("Tiket ditolak: " + err.Error())
		return
	}
	if at, err := d.o.Store.UsedAt(t.SessionID); err == nil && !at.IsZero() {
		d.notice = "Tiket sudah dipakai keluar. Silakan hubungi petugas."
		d.log(fmt.Sprintf("Tiket %s ditolak: sudah dipakai keluar pukul %s", t.SessionID, at.Format("15:04")))
		return
	}
	if !konfig.Has(d.cfg.VehicleTypes, t.Vehicle) {
		d.notice = "Tiket ini untuk " + VehicleLabel(t.Vehicle) + ", bukan untuk pintu ini."
		d.log("Tiket ditolak: jenis kendaraan tidak dilayani pintu ini")
		return
	}

	p := &Pending{SessionID: t.SessionID, Vehicle: t.Vehicle, VehicleLabel: VehicleLabel(t.Vehicle),
		EntryGate: t.Gate, EntryAt: t.EntryTime(), TariffID: t.TariffID, TariffVersion: t.TariffVersion}

	// Coba hitung di server dulu; jika tidak bisa, hitung sendiri.
	resp, err := d.checkoutOnline(ctx, code)
	switch {
	case err == nil && resp.Status == pesan.CheckoutOK:
		p.Amount, p.ExitAt, p.Note = resp.Amount, resp.ExitAt, resp.Note
	case err == nil && resp.Status == pesan.CheckoutUsed:
		d.notice = "Tiket sudah dipakai keluar. Silakan hubungi petugas."
		d.log(fmt.Sprintf("Tiket %s ditolak server: %s", t.SessionID, resp.Message))
		return
	case err == nil && resp.Status == pesan.CheckoutInvalid:
		d.notice = "Tiket tidak sah. Silakan hubungi petugas."
		d.log("Tiket ditolak server: " + resp.Message)
		return
	default:
		if err != nil {
			d.log("Server tidak menjawab, tarif dihitung di pintu")
		} else {
			d.log("Server tidak bisa menghitung (" + resp.Message + "), tarif dihitung di pintu")
		}
		if err := d.calcLocal(p); err != nil {
			d.notice = "Tarif tidak bisa dihitung. Silakan hubungi petugas."
			d.fail("Hitung tarif gagal: " + err.Error())
			return
		}
	}
	p.Duration = formatDuration(p.ExitAt.Sub(p.EntryAt))
	p.AmountText = Rupiah(p.Amount)
	d.pending = p
	d.notice = ""
	if p.Amount == 0 {
		d.finishExit("free")
		return
	}
	d.phase = PhaseAwaitingPayment
	d.setMessage()
	d.log(fmt.Sprintf("Tiket %s: %s, lama %s, tarif %s%s", p.SessionID, p.VehicleLabel, p.Duration, p.AmountText, offlineNote(p.CalcOffline)))
}

func offlineNote(off bool) string {
	if off {
		return " (dihitung di pintu)"
	}
	return ""
}

func (d *Door) checkoutOnline(ctx context.Context, code string) (pesan.Response, error) {
	if d.o.Link == nil || !d.o.Link.Online() {
		return pesan.Response{}, errors.New("offline")
	}
	cctx, cancel := context.WithTimeout(ctx, d.o.CheckoutTimeout)
	defer cancel()
	return d.o.Link.Checkout(cctx, pesan.Request{ID: randomID(), Type: pesan.ReqCheckout, At: d.o.Now(), Ticket: code})
}

// calcLocal menghitung tarif dengan salinan profil tarif di pintu, memakai
// versi yang tercetak di tiket.
func (d *Door) calcLocal(p *Pending) error {
	prof, err := d.o.Store.Tariff(p.TariffID, p.TariffVersion)
	if err != nil {
		return err
	}
	if prof == nil {
		// Versi di tiket belum pernah diterima pintu ini (misalnya baru
		// berubah saat offline). Pakai profil yang sedang berlaku.
		cur := d.cfg.Tariff
		prof = &cur
		p.Note = fmt.Sprintf("versi tarif %d tidak ada di pintu, dipakai versi %d", p.TariffVersion, cur.Version)
	}
	p.ExitAt = d.o.Now()
	res, err := prof.Calculate(tarif.Public, p.Vehicle, p.EntryAt, p.ExitAt)
	if err != nil {
		return err
	}
	p.Amount = res.Amount
	if p.Note == "" {
		p.Note = res.Note
	}
	p.CalcOffline = true
	return nil
}

func (d *Door) handleOperator(c opCmd) error {
	if d.role() != konfig.RoleExit {
		return errors.New("aksi operator hanya ada di pintu keluar")
	}
	switch c.action {
	case OpCash:
		if d.phase != PhaseAwaitingPayment || d.pending == nil {
			return errors.New("tidak ada transaksi yang menunggu bayar")
		}
		d.finishExit(konfig.PayCash)
		return nil
	case OpCancel:
		if d.pending == nil {
			return errors.New("tidak ada transaksi yang bisa dibatalkan")
		}
		d.log("Transaksi " + d.pending.SessionID + " dibatalkan operator")
		d.pending = nil
		d.phase = PhaseIdle
		if d.presence {
			d.phase = PhaseReady
		}
		d.notice = ""
		d.setMessage()
		return nil
	case OpLost:
		if d.phase == PhaseAwaitingPayment || d.phase == PhaseGateOpen {
			return errors.New("selesaikan transaksi yang sedang berjalan dulu")
		}
		if !konfig.Has(d.cfg.VehicleTypes, c.vehicle) {
			return fmt.Errorf("jenis kendaraan %q tidak dilayani pintu ini", c.vehicle)
		}
		res, err := d.cfg.Tariff.LostTicket(tarif.Public, c.vehicle)
		if err != nil {
			return err
		}
		now := d.o.Now()
		d.pending = &Pending{SessionID: "HILANG-" + tiket.NewSessionID(now), Vehicle: c.vehicle,
			VehicleLabel: VehicleLabel(c.vehicle), EntryAt: now, ExitAt: now, Amount: res.Amount,
			AmountText: Rupiah(res.Amount), Note: res.Note, Lost: true,
			TariffID: d.cfg.Tariff.ID, TariffVersion: d.cfg.Tariff.Version, Duration: "-"}
		if res.Amount == 0 {
			d.finishExit("free")
			return nil
		}
		d.phase = PhaseAwaitingPayment
		d.setMessage()
		d.log(fmt.Sprintf("Tiket hilang %s: denda %s", VehicleLabel(c.vehicle), d.pending.AmountText))
		return nil
	}
	return fmt.Errorf("aksi %q tidak dikenal", c.action)
}

func (d *Door) finishExit(payment string) {
	p := d.pending
	ev := d.newEvent(pesan.EventExit)
	ev.At = p.ExitAt
	ev.Offline = d.o.Link == nil || !d.o.Link.Online()
	ev.Exit = &pesan.Exit{SessionID: p.SessionID, EntryAt: p.EntryAt, EntryGate: p.EntryGate, ExitAt: p.ExitAt,
		Vehicle: p.Vehicle, TariffID: p.TariffID, TariffVersion: p.TariffVersion, Amount: p.Amount,
		Payment: payment, LostTicket: p.Lost, CalcOffline: p.CalcOffline}
	err := d.o.Store.SaveExit(p.SessionID, p.ExitAt, p.Amount, payment, d.eventMsg(ev))
	if errors.Is(err, ErrAlreadyUsed) {
		d.notice = "Tiket sudah dipakai keluar. Silakan hubungi petugas."
		d.log("Tiket " + p.SessionID + " ternyata sudah dipakai, palang tidak dibuka")
		d.pending = nil
		d.phase = PhaseIdle
		if d.presence {
			d.phase = PhaseReady
		}
		d.setMessage()
		return
	}
	if err != nil {
		// Jangan buka palang jika transaksi tidak tersimpan.
		d.fail("Menyimpan transaksi gagal, palang tidak dibuka: " + err.Error())
		return
	}
	d.nudgeFlush()
	if payment == "free" {
		d.log(fmt.Sprintf("Tiket %s keluar tanpa biaya%s", p.SessionID, noteSuffix(p.Note)))
	} else {
		d.log(fmt.Sprintf("Tiket %s lunas tunai %s", p.SessionID, p.AmountText))
	}
	d.pending = nil
	d.openGate("lunas")
}

func noteSuffix(n string) string {
	if n == "" {
		return ""
	}
	return " (" + n + ")"
}

// --- palang ---

func (d *Door) openGate(reason string) {
	if err := d.o.Gate.Open(); err != nil {
		d.fail("Palang gagal dibuka: " + err.Error())
		return
	}
	d.gateOpen = true
	d.phase = PhaseGateOpen
	d.notice = ""
	d.gateGen++
	gen := d.gateGen
	d.setMessage()
	d.queueGateEvent("open", reason)
	secs := 30
	if d.cfg != nil {
		secs = d.cfg.AutoClose()
	}
	time.AfterFunc(time.Duration(secs)*time.Second, func() { d.in <- gateTimeout{gen} })
}

func (d *Door) closeGate(reason string) {
	if err := d.o.Gate.Close(); err != nil {
		d.fail("Palang gagal ditutup: " + err.Error())
	}
	d.gateOpen = false
	d.queueGateEvent("close", reason)
	if d.phase == PhaseGateOpen {
		d.phase = PhaseIdle
		if d.presence {
			d.phase = PhaseReady
		}
	}
	d.notice = ""
	d.applyPendingConfig()
	d.setMessage()
}

func (d *Door) queueGateEvent(action, reason string) {
	ev := d.newEvent(pesan.EventGate)
	ev.Gate = &pesan.Gate{Action: action, Reason: reason}
	m := d.eventMsg(ev)
	if err := d.o.Store.Enqueue(m.topic, m.payload, ev.At); err != nil {
		slog.Error("antrean event palang gagal", "err", err)
	}
	d.nudgeFlush()
}

// --- config ---

func (d *Door) handleConfig(payload []byte) {
	var c konfig.Door
	if err := json.Unmarshal(payload, &c); err != nil {
		d.ackConfig(0, "rejected", "config bukan JSON yang sah: "+err.Error())
		return
	}
	if d.cfg != nil && c.Version == d.cfg.Version {
		return // config yang sama dikirim ulang (retained)
	}
	if d.cfg != nil && c.Version < d.cfg.Version {
		d.ackConfig(c.Version, "rejected", fmt.Sprintf("versi %d lebih lama dari versi yang dipakai (%d)", c.Version, d.cfg.Version))
		return
	}
	if c.Site != d.o.Site || c.Device != d.o.Device {
		d.ackConfig(c.Version, "rejected", "config ini untuk perangkat lain")
		return
	}
	if err := c.Validate(); err != nil {
		d.ackConfig(c.Version, "rejected", err.Error())
		d.log("Config versi " + fmt.Sprint(c.Version) + " ditolak: " + err.Error())
		return
	}
	if d.phase == PhaseAwaitingPayment || d.phase == PhaseGateOpen {
		d.pendCfg = &c
		d.log(fmt.Sprintf("Config versi %d menunggu transaksi selesai", c.Version))
		return
	}
	d.applyConfig(c)
}

func (d *Door) applyPendingConfig() {
	if d.pendCfg != nil && d.pending == nil {
		c := *d.pendCfg
		d.pendCfg = nil
		d.applyConfig(c)
	}
}

func (d *Door) applyConfig(c konfig.Door) {
	if err := d.o.Store.SaveConfig(c); err != nil {
		d.ackConfig(c.Version, "rejected", "gagal menyimpan config: "+err.Error())
		return
	}
	d.cfg = &c
	if d.phase == PhaseNoConfig {
		d.phase = PhaseIdle
		if d.presence {
			d.phase = PhaseReady
		}
	}
	d.setMessage()
	d.ackConfig(c.Version, "applied", "")
	d.log(fmt.Sprintf("Config versi %d dipakai (peran %s, tarif %s versi %d)", c.Version, c.Role, c.Tariff.ID, c.Tariff.Version))
}

func (d *Door) ackConfig(version int, status, msg string) {
	b, _ := json.Marshal(pesan.ConfigAck{Version: version, Status: status, Message: msg})
	topic := pesan.DeviceTopic(d.o.Site, d.o.Device, pesan.LeafConfigAck)
	if err := d.o.Store.Enqueue(topic, b, d.o.Now()); err != nil {
		slog.Error("antrean config ack gagal", "err", err)
	}
	d.nudgeFlush()
}

// --- pengiriman ke server ---

func (d *Door) newEvent(typ string) pesan.Event {
	return pesan.Event{ID: randomID(), Type: typ, Site: d.o.Site, Device: d.o.Device, At: d.o.Now(),
		Offline: d.o.Link == nil || !d.o.Link.Online()}
}

func (d *Door) eventMsg(ev pesan.Event) outMsg {
	b, _ := json.Marshal(ev)
	return outMsg{topic: pesan.DeviceTopic(d.o.Site, d.o.Device, pesan.LeafEvent), payload: b}
}

func (d *Door) nudgeFlush() {
	select {
	case d.flush <- struct{}{}:
	default:
	}
}

// flushLoop mengirim antrean ke server sesuai urutan. Pesan dihapus dari
// antrean hanya setelah broker mengonfirmasi (QoS 1). Jika terkirim dua
// kali, server menolak yang kedua berdasarkan ID event.
func (d *Door) flushLoop(ctx context.Context) {
	t := time.NewTicker(d.o.FlushInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-d.flush:
		}
		d.flushOnce(ctx)
	}
}

// FlushOnce mengirim antrean sekali (dipakai juga oleh tes).
func (d *Door) flushOnce(ctx context.Context) int {
	d.flushMu.Lock()
	defer d.flushMu.Unlock()
	if d.o.Link == nil || !d.o.Link.Online() {
		return 0
	}
	sent := 0
	for {
		batch, err := d.o.Store.Peek(50)
		if err != nil || len(batch) == 0 {
			return sent
		}
		for _, q := range batch {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := d.o.Link.Publish(pctx, q.topic, q.payload, false)
			cancel()
			if err != nil {
				return sent
			}
			if err := d.o.Store.Ack(q.seq); err != nil {
				slog.Error("menghapus antrean gagal", "err", err)
				return sent
			}
			sent++
		}
		d.refreshQueue()
	}
}

func (d *Door) refreshQueue() {
	n := d.o.Store.QueueLength()
	d.mu.Lock()
	d.snap.QueueLength = n
	d.mu.Unlock()
}

func (d *Door) heartbeatLoop(ctx context.Context) {
	t := time.NewTicker(d.o.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		d.refreshQueue()
		if d.o.Link == nil || !d.o.Link.Online() {
			continue
		}
		s := d.State()
		b, _ := json.Marshal(pesan.Heartbeat{At: d.o.Now(), AppVersion: d.o.AppVersion,
			ConfigVersion: s.ConfigVersion, QueueLength: s.QueueLength, State: s.Phase})
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = d.o.Link.Publish(pctx, pesan.DeviceTopic(d.o.Site, d.o.Device, pesan.LeafHeartbeat), b, false)
		cancel()
	}
}

// --- keadaan dan layar ---

func (d *Door) fail(msg string) {
	slog.Error(msg)
	d.log(msg)
	ev := d.newEvent(pesan.EventError)
	ev.Error = msg
	m := d.eventMsg(ev)
	_ = d.o.Store.Enqueue(m.topic, m.payload, ev.At)
	d.nudgeFlush()
}

func (d *Door) log(text string) {
	slog.Info(text, "pintu", d.o.Device)
	d.recent = append([]Activity{{At: d.o.Now(), Text: text}}, d.recent...)
	if len(d.recent) > 15 {
		d.recent = d.recent[:15]
	}
}

// setMessage mengisi teks layar pelanggan sesuai tahap. Pesan khusus
// (misalnya tiket ditolak) tetap tampil sampai tahap berubah.
func (d *Door) setMessage() {
	switch d.phase {
	case PhaseNoConfig:
		d.message = "Pintu belum menerima pengaturan dari server."
	case PhaseIdle:
		if d.cfg != nil && d.cfg.Display.Welcome != "" {
			d.message = d.cfg.Display.Welcome
		} else {
			d.message = "Selamat datang."
		}
	case PhaseReady:
		if d.role() == konfig.RoleEntry {
			d.message = "Silakan tekan tombol untuk mengambil tiket."
		} else {
			d.message = "Silakan pindai tiket parkir Anda."
		}
	case PhaseAwaitingPayment:
		if d.pending != nil && d.pending.Lost {
			d.message = fmt.Sprintf("%s, tiket hilang. Tarif %s. Silakan bayar ke petugas.",
				d.pending.VehicleLabel, d.pending.AmountText)
		} else if d.pending != nil {
			d.message = fmt.Sprintf("%s, lama parkir %s. Tarif %s. Silakan bayar ke petugas.",
				d.pending.VehicleLabel, d.pending.Duration, d.pending.AmountText)
		}
	case PhaseGateOpen:
		if d.role() == konfig.RoleEntry {
			d.message = "Silakan ambil tiket dan masuk. Simpan tiket Anda."
		} else {
			d.message = "Terima kasih. Hati-hati di jalan."
		}
	}
}

func (d *Door) publishState() {
	msg := d.message
	if d.notice != "" {
		msg = d.notice
	}
	s := State{Site: d.o.Site, Device: d.o.Device, Role: d.role(), Phase: d.phase, Message: msg,
		Presence: d.presence, GateOpen: d.gateOpen, Pending: d.pending, LastTicket: d.lastQR,
		Recent: append([]Activity(nil), d.recent...), QueueLength: d.o.Store.QueueLength()}
	if d.cfg != nil {
		s.ConfigVersion = d.cfg.Version
		s.VehicleTypes = append([]string(nil), d.cfg.VehicleTypes...)
	}
	if d.pending != nil {
		p := *d.pending
		s.Pending = &p
	}
	d.mu.Lock()
	d.snap = s
	d.mu.Unlock()
}

// --- bantuan ---

// VehicleLabel mengubah kode kendaraan menjadi teks layar.
func VehicleLabel(v string) string {
	switch v {
	case tarif.Car:
		return "Mobil"
	case tarif.Motorcycle:
		return "Motor"
	}
	return v
}

// Rupiah memformat angka, misalnya 12000 menjadi "Rp 12.000".
func Rupiah(n int64) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-Rp " + b.String()
	}
	return "Rp " + b.String()
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h >= 24 {
		return fmt.Sprintf("%d hari %d jam %d menit", h/24, h%24, m)
	}
	if h > 0 {
		return fmt.Sprintf("%d jam %d menit", h, m)
	}
	return fmt.Sprintf("%d menit", m)
}

func randomID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
