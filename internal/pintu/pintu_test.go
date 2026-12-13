package pintu

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"parkir/internal/konfig"
	"parkir/internal/perangkat"
	"parkir/internal/pesan"
	"parkir/internal/tarif"
)

var testKey = []byte("kunci-uji-0123456789abcdef")

// fakeLink meniru jalur ke server; online bisa dimatikan untuk meniru
// internet putus.
type fakeLink struct {
	mu        sync.Mutex
	online    bool
	published []string // payload yang sudah diterima "broker"
	topics    []string
	failNext  int // jumlah publish berikutnya yang gagal di tengah jalan
	checkout  func(pesan.Request) (pesan.Response, error)
}

func (f *fakeLink) Online() bool     { f.mu.Lock(); defer f.mu.Unlock(); return f.online }
func (f *fakeLink) setOnline(v bool) { f.mu.Lock(); f.online = v; f.mu.Unlock() }
func (f *fakeLink) Publish(_ context.Context, topic string, payload []byte, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online {
		return errors.New("offline")
	}
	if f.failNext > 0 {
		f.failNext--
		return errors.New("koneksi putus di tengah kirim")
	}
	f.published = append(f.published, string(payload))
	f.topics = append(f.topics, topic)
	return nil
}
func (f *fakeLink) Checkout(ctx context.Context, r pesan.Request) (pesan.Response, error) {
	if f.checkout == nil {
		<-ctx.Done() // server diam
		return pesan.Response{}, ctx.Err()
	}
	return f.checkout(r)
}
func (f *fakeLink) events(typ string) []pesan.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []pesan.Event
	for i, p := range f.published {
		if !strings.HasSuffix(f.topics[i], "/event") {
			continue
		}
		var e pesan.Event
		_ = json.Unmarshal([]byte(p), &e)
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func profile(version int, carFirstHour int64) tarif.Profile {
	return tarif.Profile{ID: "mall", Version: version, Rules: []tarif.Rule{
		{UserType: tarif.Public, VehicleType: tarif.Car, Kind: tarif.KindHourly, GraceMinutes: 15,
			FirstHour: carFirstHour, NextHour: 4000, DailyMax: 50000, LostTicketFee: 75000},
		{UserType: tarif.Public, VehicleType: tarif.Motorcycle, Kind: tarif.KindFlat, FlatAmount: 2000, LostTicketFee: 25000},
	}}
}

func doorConfig(role, device string, version int, p tarif.Profile) konfig.Door {
	c := konfig.Door{Version: version, Site: "mall-a", Device: device, Role: role,
		VehicleTypes: []string{tarif.Car, tarif.Motorcycle}, ANPR: "off", Tariff: p,
		Display: konfig.Display{SiteName: "Mall Uji"}}
	if role == konfig.RoleEntry {
		c.EntryMethods = []string{konfig.MethodQRTicket}
	} else {
		c.ExitMethods = []string{konfig.MethodQRTicket}
		c.PaymentMethods = []string{konfig.PayCash}
	}
	return c
}

type rig struct {
	door    *Door
	gate    *perangkat.SimGate
	printer *perangkat.SimPrinter
	link    *fakeLink
	clock   *clock
	store   *Store
	cancel  context.CancelFunc
}

func newRig(t *testing.T, role, device string, clk *clock) *rig {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), "pintu.db"))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{gate: &perangkat.SimGate{}, printer: &perangkat.SimPrinter{}, link: &fakeLink{online: true}, clock: clk, store: st}
	r.door, err = New(Options{Site: "mall-a", Device: device, TicketKey: testKey, Store: st, Gate: r.gate,
		Printer: r.printer, Link: r.link, Now: clk.Now, CheckoutTimeout: 50 * time.Millisecond,
		FlushInterval: -1, HeartbeatInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go r.door.Run(ctx)
	t.Cleanup(func() { cancel(); st.Close() })
	b, _ := json.Marshal(doorConfig(role, device, 1, profile(1, 5000)))
	r.door.HandleConfig(b)
	r.waitPhase(t, PhaseIdle)
	return r
}

// sync menunggu semua kejadian sebelumnya selesai diproses.
func (r *rig) sync(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = r.door.Operator(ctx, "noop", "")
}

func (r *rig) waitPhase(t *testing.T, phase string) {
	t.Helper()
	r.sync(t)
	if got := r.door.State().Phase; got != phase {
		t.Fatalf("tahap %s, harusnya %s (pesan: %s, aktivitas: %v)", got, phase, r.door.State().Message, r.door.State().Recent)
	}
}

func (r *rig) in(in perangkat.Input) { r.door.Input(in) }

func (r *rig) flush() int { return r.door.flushOnce(context.Background()) }

func (r *rig) issueTicket(t *testing.T, vehicle string) string {
	t.Helper()
	r.in(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	r.in(perangkat.Input{Kind: perangkat.InButton, Vehicle: vehicle})
	r.waitPhase(t, PhaseGateOpen)
	if !r.gate.IsOpen() {
		t.Fatal("palang masuk harus terbuka")
	}
	r.in(perangkat.Input{Kind: perangkat.InPassed})
	r.waitPhase(t, PhaseIdle)
	p := r.printer.Printed()
	return p[len(p)-1].QR
}

func TestEntryExitOfflineCash(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	out := newRig(t, konfig.RoleExit, "keluar-1", clk)

	// Internet putus di kedua pintu sejak awal.
	in.link.setOnline(false)
	out.link.setOnline(false)

	code := in.issueTicket(t, tarif.Car)
	if in.store.QueueLength() == 0 {
		t.Fatal("data masuk harus menunggu di antrean")
	}

	clk.Add(2*time.Hour + 10*time.Minute) // 3 jam ditagih: 5000 + 4000 + 4000
	out.in(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: code})
	out.waitPhase(t, PhaseAwaitingPayment)
	st := out.door.State()
	if st.Pending.Amount != 13000 || !st.Pending.CalcOffline {
		t.Fatalf("tarif offline salah: %+v", st.Pending)
	}
	if out.gate.IsOpen() {
		t.Fatal("palang tidak boleh terbuka sebelum bayar")
	}
	if err := out.door.Operator(context.Background(), OpCash, ""); err != nil {
		t.Fatal(err)
	}
	out.waitPhase(t, PhaseGateOpen)
	out.in(perangkat.Input{Kind: perangkat.InPassed})
	out.waitPhase(t, PhaseIdle)

	// Tiket yang sama dipakai lagi: ditolak, palang tetap tertutup.
	opens := out.gate.Opens
	out.in(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: code})
	out.waitPhase(t, PhaseReady)
	if out.gate.Opens != opens || !strings.Contains(out.door.State().Message, "sudah dipakai") {
		t.Fatalf("tiket bekas harus ditolak: %s", out.door.State().Message)
	}

	// Internet kembali: semua data terkirim, lalu tidak ada yang terkirim dua kali.
	in.link.setOnline(true)
	out.link.setOnline(true)
	in.flush()
	out.flush()
	if in.store.QueueLength() != 0 || out.store.QueueLength() != 0 {
		t.Fatal("antrean harus kosong setelah tersambung")
	}
	if n := len(in.link.events(pesan.EventEntry)); n != 1 {
		t.Fatalf("event masuk terkirim %d kali", n)
	}
	exits := out.link.events(pesan.EventExit)
	if len(exits) != 1 || exits[0].Exit.Amount != 13000 || exits[0].Exit.Payment != konfig.PayCash || !exits[0].Offline {
		t.Fatalf("event keluar salah: %+v", exits)
	}
	if in.flush()+out.flush() != 0 {
		t.Fatal("tidak boleh ada kiriman ulang")
	}
}

func TestOutboxSurvivesFailedSend(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	in.flush()
	for i := 0; i < 3; i++ {
		in.issueTicket(t, tarif.Motorcycle)
	}
	before := in.store.QueueLength()
	in.link.mu.Lock()
	in.link.failNext = 1
	in.link.mu.Unlock()
	in.flush() // kiriman pertama gagal, tidak ada yang hilang
	if in.store.QueueLength() != before {
		t.Fatalf("antrean berubah setelah gagal kirim: %d -> %d", before, in.store.QueueLength())
	}
	in.flush()
	if in.store.QueueLength() != 0 || len(in.link.events(pesan.EventEntry)) != 3 {
		t.Fatalf("antrean %d, event masuk %d", in.store.QueueLength(), len(in.link.events(pesan.EventEntry)))
	}
}

func TestQueueSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pintu.db")
	st, _ := OpenStore(path)
	clk := &clock{t: time.Now()}
	d, _ := New(Options{Site: "mall-a", Device: "masuk-1", TicketKey: testKey, Store: st, Gate: &perangkat.SimGate{},
		Printer: &perangkat.SimPrinter{}, Now: clk.Now, FlushInterval: -1, HeartbeatInterval: -1})
	ctx, cancel := context.WithCancel(context.Background())
	go d.Run(ctx)
	b, _ := json.Marshal(doorConfig(konfig.RoleEntry, "masuk-1", 1, profile(1, 5000)))
	d.HandleConfig(b)
	d.Input(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	d.Input(perangkat.Input{Kind: perangkat.InButton, Vehicle: tarif.Car})
	_ = d.Operator(context.Background(), "noop", "")
	cancel()
	n := st.QueueLength()
	st.Close()

	// Program dijalankan ulang (misalnya listrik padam).
	st2, _ := OpenStore(path)
	defer st2.Close()
	if st2.QueueLength() != n || n == 0 {
		t.Fatalf("antrean hilang setelah restart: %d -> %d", n, st2.QueueLength())
	}
	cfg, _ := st2.LoadConfig()
	if cfg == nil || cfg.Version != 1 {
		t.Fatal("config harus tetap ada setelah restart")
	}
}

func TestExitOnlineUsesServerAmount(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	out := newRig(t, konfig.RoleExit, "keluar-1", clk)
	code := in.issueTicket(t, tarif.Car)
	out.link.checkout = func(r pesan.Request) (pesan.Response, error) {
		return pesan.Response{ID: r.ID, Status: pesan.CheckoutOK, Amount: 9000, ExitAt: clk.Now()}, nil
	}
	clk.Add(90 * time.Minute)
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: code})
	out.waitPhase(t, PhaseAwaitingPayment)
	if p := out.door.State().Pending; p.Amount != 9000 || p.CalcOffline {
		t.Fatalf("harus pakai hasil server: %+v", p)
	}

	// Server bilang tiket sudah dipakai (misalnya keluar lewat pintu lain).
	_ = out.door.Operator(context.Background(), OpCancel, "")
	out.link.checkout = func(r pesan.Request) (pesan.Response, error) {
		return pesan.Response{ID: r.ID, Status: pesan.CheckoutUsed, Message: "sudah keluar"}, nil
	}
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: code})
	out.waitPhase(t, PhaseIdle)
	if out.gate.Opens != 0 {
		t.Fatal("palang tidak boleh terbuka")
	}
}

func TestServerSilentFallsBackToLocal(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	out := newRig(t, konfig.RoleExit, "keluar-1", clk)
	code := in.issueTicket(t, tarif.Motorcycle)
	clk.Add(5 * time.Hour)
	// link online tetapi server tidak menjawab (checkout nil = diam)
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: code})
	out.waitPhase(t, PhaseAwaitingPayment)
	if p := out.door.State().Pending; p.Amount != 2000 || !p.CalcOffline {
		t.Fatalf("harus dihitung di pintu: %+v", p)
	}
}

func TestGraceOpensWithoutPayment(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	out := newRig(t, konfig.RoleExit, "keluar-1", clk)
	out.link.setOnline(false)
	code := in.issueTicket(t, tarif.Car)
	clk.Add(10 * time.Minute)
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: code})
	out.waitPhase(t, PhaseGateOpen)
	out.link.setOnline(true)
	out.flush()
	ex := out.link.events(pesan.EventExit)
	if len(ex) != 1 || ex[0].Exit.Amount != 0 || ex[0].Exit.Payment != "free" {
		t.Fatalf("event keluar gratis salah: %+v", ex)
	}
}

func TestTamperedTicketRejected(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	out := newRig(t, konfig.RoleExit, "keluar-1", clk)
	out.in(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: "PK1.eyJzIjoiQUJDIiwidCI6MX0.AAAAAAAAAAAAAAAAAAAAAA"})
	out.waitPhase(t, PhaseReady)
	if out.gate.Opens != 0 || !strings.Contains(out.door.State().Message, "tidak sah") {
		t.Fatalf("tiket palsu harus ditolak: %s", out.door.State().Message)
	}
}

func TestOldTariffVersionStillUsed(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	out := newRig(t, konfig.RoleExit, "keluar-1", clk)
	out.link.setOnline(false)
	code := in.issueTicket(t, tarif.Car) // tarif versi 1: jam pertama 5000

	// Tarif dinaikkan (versi 2: jam pertama 8000) setelah mobil masuk.
	b, _ := json.Marshal(doorConfig(konfig.RoleExit, "keluar-1", 2, profile(2, 8000)))
	out.door.HandleConfig(b)
	out.sync(t)
	if out.door.State().ConfigVersion != 2 {
		t.Fatal("config versi 2 harus dipakai")
	}
	clk.Add(30 * time.Minute)
	out.in(perangkat.Input{Kind: perangkat.InScan, Code: code})
	out.waitPhase(t, PhaseAwaitingPayment)
	if a := out.door.State().Pending.Amount; a != 5000 {
		t.Fatalf("kendaraan lama harus memakai tarif saat masuk (5000), dapat %d", a)
	}
}

func TestLostTicket(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	out := newRig(t, konfig.RoleExit, "keluar-1", clk)
	if err := out.door.Operator(context.Background(), OpLost, tarif.Car); err != nil {
		t.Fatal(err)
	}
	out.waitPhase(t, PhaseAwaitingPayment)
	if a := out.door.State().Pending.Amount; a != 75000 {
		t.Fatalf("denda tiket hilang %d", a)
	}
	if err := out.door.Operator(context.Background(), OpCash, ""); err != nil {
		t.Fatal(err)
	}
	out.waitPhase(t, PhaseGateOpen)
}

func TestConfigRules(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)

	// Config untuk perangkat lain dan config tidak sah ditolak.
	other := doorConfig(konfig.RoleEntry, "masuk-9", 5, profile(1, 5000))
	b, _ := json.Marshal(other)
	in.door.HandleConfig(b)
	bad := doorConfig(konfig.RoleEntry, "masuk-1", 6, profile(1, 5000))
	bad.EntryMethods = []string{konfig.MethodEmoney}
	b, _ = json.Marshal(bad)
	in.door.HandleConfig(b)
	in.sync(t)
	if in.door.State().ConfigVersion != 1 {
		t.Fatal("config salah tidak boleh dipakai")
	}

	// Config baru saat palang terbuka menunggu kendaraan lewat dulu.
	in.in(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	in.in(perangkat.Input{Kind: perangkat.InButton, Vehicle: tarif.Car})
	good := doorConfig(konfig.RoleEntry, "masuk-1", 7, profile(2, 6000))
	good.VehicleTypes = []string{tarif.Motorcycle}
	b, _ = json.Marshal(good)
	in.door.HandleConfig(b)
	in.waitPhase(t, PhaseGateOpen)
	if in.door.State().ConfigVersion != 1 {
		t.Fatal("config tidak boleh berganti di tengah transaksi")
	}
	in.in(perangkat.Input{Kind: perangkat.InPassed})
	in.waitPhase(t, PhaseIdle)
	if in.door.State().ConfigVersion != 7 {
		t.Fatal("config harus dipakai setelah transaksi selesai")
	}

	// Tombol mobil sekarang tidak berlaku.
	before := len(in.printer.Printed())
	in.in(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	in.in(perangkat.Input{Kind: perangkat.InButton, Vehicle: tarif.Car})
	in.waitPhase(t, PhaseReady)
	if len(in.printer.Printed()) != before {
		t.Fatal("tiket mobil tidak boleh dicetak")
	}

	in.flush()
	var acks []pesan.ConfigAck
	in.link.mu.Lock()
	for i, p := range in.link.published {
		if strings.HasSuffix(in.link.topics[i], "/config/ack") {
			var a pesan.ConfigAck
			_ = json.Unmarshal([]byte(p), &a)
			acks = append(acks, a)
		}
	}
	in.link.mu.Unlock()
	statuses := map[int]string{}
	for _, a := range acks {
		statuses[a.Version] = a.Status
	}
	if statuses[1] != "applied" || statuses[5] != "rejected" || statuses[6] != "rejected" || statuses[7] != "applied" {
		t.Fatalf("laporan config salah: %+v", acks)
	}
}

func TestPrinterFailureKeepsGateClosed(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	in.printer.Fail = errors.New("kertas habis")
	in.in(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	in.in(perangkat.Input{Kind: perangkat.InButton, Vehicle: tarif.Car})
	in.waitPhase(t, PhaseReady)
	if in.gate.Opens != 0 {
		t.Fatal("palang tidak boleh terbuka jika tiket gagal dicetak")
	}
}

func TestButtonWithoutVehicleIgnored(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)}
	in := newRig(t, konfig.RoleEntry, "masuk-1", clk)
	in.in(perangkat.Input{Kind: perangkat.InButton, Vehicle: tarif.Car})
	in.waitPhase(t, PhaseIdle)
	if len(in.printer.Printed()) != 0 {
		t.Fatal("tiket tidak boleh dicetak tanpa kendaraan")
	}
}

func TestRupiah(t *testing.T) {
	for n, want := range map[int64]string{0: "Rp 0", 500: "Rp 500", 5000: "Rp 5.000", 1250000: "Rp 1.250.000"} {
		if got := Rupiah(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}
