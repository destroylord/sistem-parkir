// Tes ujung ke ujung: broker MQTT, server, pintu masuk dan pintu keluar
// (perangkat simulasi) berjalan bersama di satu proses.
package e2e

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/paho"

	"parkir/internal/konfig"
	"parkir/internal/mqttx"
	"parkir/internal/perangkat"
	"parkir/internal/pesan"
	"parkir/internal/pintu"
	"parkir/internal/server"
	"parkir/internal/tarif"
	"parkir/internal/tiket"
)

const site = "mall-uji"

var key = []byte("kunci-uji-coba-0123456789")

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("tidak terjadi dalam 15 detik: %s", what)
}

type serverRig struct {
	srv    *server.Server
	client *mqttx.Client
}

type pub struct {
	mu sync.Mutex
	c  *mqttx.Client
}

func (p *pub) Publish(ctx context.Context, topic string, b []byte, retain bool, props *paho.PublishProperties) error {
	p.mu.Lock()
	c := p.c
	p.mu.Unlock()
	if c == nil {
		return mqttx.ErrOffline
	}
	return c.Publish(ctx, topic, b, retain, props)
}

func connectServer(t *testing.T, ctx context.Context, url string, srv *server.Server, p *pub) *mqttx.Client {
	c, err := mqttx.Connect(ctx, mqttx.Options{URL: url, ClientID: "parkir-server", CleanStart: false, SessionExpiry: 3600,
		Subs: []paho.SubscribeOptions{
			{Topic: pesan.SubAllEvents, QoS: 1}, {Topic: pesan.SubAllReq, QoS: 1},
			{Topic: pesan.SubAllConfigAck, QoS: 1}, {Topic: pesan.SubAllStatus, QoS: 1},
		},
		Handler: func(m *paho.Publish) { srv.HandleMessage(ctx, m) },
		Will:    server.StatusWill(),
		OnUp:    func() { srv.PublishAllConfigs(ctx); srv.Announce(ctx, true) },
	})
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.c = c
	p.mu.Unlock()
	if err := c.AwaitConnection(ctx); err != nil {
		t.Fatal(err)
	}
	return c
}

type doorRig struct {
	door    *pintu.Door
	gate    *perangkat.SimGate
	printer *perangkat.SimPrinter
	link    *pintu.MQTTLink
}

func startDoor(t *testing.T, ctx context.Context, url, device string, clk *clock) *doorRig {
	st, err := pintu.OpenStore(filepath.Join(t.TempDir(), device+".db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &doorRig{gate: &perangkat.SimGate{}, printer: &perangkat.SimPrinter{}}
	r.door, err = pintu.New(pintu.Options{Site: site, Device: device, TicketKey: key, Store: st, Gate: r.gate,
		Printer: r.printer, Now: clk.Now, CheckoutTimeout: 400 * time.Millisecond,
		FlushInterval: 200 * time.Millisecond, HeartbeatInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	r.link, err = pintu.DialMQTT(ctx, pintu.LinkOptions{URL: url, Site: site, Device: device, OnConfig: r.door.HandleConfig})
	if err != nil {
		t.Fatal(err)
	}
	r.door.SetLink(r.link)
	go r.door.Run(ctx)
	return r
}

func (r *doorRig) phase() string { return r.door.State().Phase }

func TestEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr := freePort(t)
	url := "mqtt://" + addr
	broker, err := mqttx.StartBroker(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { broker.Close() }()

	clk := &clock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.FixedZone("WIB", 7*3600))}
	st, err := server.OpenStore(filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p := &pub{}
	srv := &server.Server{Store: st, Keys: map[string][]byte{site: key}, Pub: p, Now: clk.Now}

	// Admin menyimpan tarif dan config pintu sebelum server tersambung:
	// config dikirim saat tersambung.
	prof, err := srv.SetTariff(ctx, tarif.Profile{ID: "mall-umum", Rules: []tarif.Rule{
		{UserType: tarif.Public, VehicleType: tarif.Car, Kind: tarif.KindHourly, GraceMinutes: 15,
			FirstHour: 5000, NextHour: 4000, DailyMax: 50000, LostTicketFee: 75000},
		{UserType: tarif.Public, VehicleType: tarif.Motorcycle, Kind: tarif.KindFlat, FlatAmount: 2000, LostTicketFee: 25000},
	}})
	if err != nil || prof.Version != 1 {
		t.Fatalf("simpan tarif: %v %+v", err, prof)
	}
	both := []string{tarif.Car, tarif.Motorcycle}
	if _, err := srv.SetDoor(ctx, site, "masuk-1", server.DoorRequest{Role: konfig.RoleEntry, VehicleTypes: both,
		EntryMethods: []string{konfig.MethodQRTicket}, TariffProfileID: "mall-umum"}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.SetDoor(ctx, site, "keluar-1", server.DoorRequest{Role: konfig.RoleExit, VehicleTypes: both,
		ExitMethods: []string{konfig.MethodQRTicket}, PaymentMethods: []string{konfig.PayCash}, TariffProfileID: "mall-umum"}); err != nil {
		t.Fatal(err)
	}
	// Config yang tidak sah ditolak sebelum dikirim.
	if _, err := srv.SetDoor(ctx, site, "keluar-1", server.DoorRequest{Role: konfig.RoleExit, VehicleTypes: both,
		ExitMethods: []string{konfig.MethodQRTicket}, TariffProfileID: "mall-umum"}); err == nil {
		t.Fatal("pintu keluar tanpa metode bayar harus ditolak")
	}

	sc := connectServer(t, ctx, url, srv, p)
	in := startDoor(t, ctx, url, "masuk-1", clk)
	out := startDoor(t, ctx, url, "keluar-1", clk)
	eventually(t, "kedua pintu menerima config", func() bool {
		return in.phase() == pintu.PhaseIdle && out.phase() == pintu.PhaseIdle
	})
	eventually(t, "server mencatat config dipakai", func() bool {
		ds, _ := st.Devices()
		n := 0
		for _, d := range ds {
			if d.AckStatus == "applied" && d.Online {
				n++
			}
		}
		return n == 2
	})

	enter := func(vehicle string) string {
		t.Helper()
		before := len(in.printer.Printed())
		in.door.Input(perangkat.Input{Kind: perangkat.InPresence, Value: true})
		in.door.Input(perangkat.Input{Kind: perangkat.InButton, Vehicle: vehicle})
		eventually(t, "palang masuk terbuka", func() bool { return in.gate.IsOpen() })
		in.door.Input(perangkat.Input{Kind: perangkat.InPassed})
		eventually(t, "palang masuk tertutup", func() bool { return !in.gate.IsOpen() })
		tk := in.printer.Printed()
		if len(tk) != before+1 {
			t.Fatal("tiket tidak tercetak")
		}
		return tk[len(tk)-1].QR
	}
	exit := func(code string) pintu.Pending {
		t.Helper()
		out.door.Input(perangkat.Input{Kind: perangkat.InPresence, Value: true})
		out.door.Input(perangkat.Input{Kind: perangkat.InScan, Code: code})
		eventually(t, "tarif tampil", func() bool { return out.phase() == pintu.PhaseAwaitingPayment })
		pend := *out.door.State().Pending
		if err := out.door.Operator(ctx, pintu.OpCash, ""); err != nil {
			t.Fatal(err)
		}
		eventually(t, "palang keluar terbuka", func() bool { return out.gate.IsOpen() })
		out.door.Input(perangkat.Input{Kind: perangkat.InPassed})
		eventually(t, "palang keluar tertutup", func() bool { return !out.gate.IsOpen() })
		return pend
	}
	session := func(code string) func() *server.Session {
		tk, err := tiket.Verify(code, key)
		if err != nil {
			t.Fatal(err)
		}
		return func() *server.Session {
			s, _ := st.GetSession(tk.SessionID)
			return s
		}
	}

	// 1. Semua tersambung: tarif dihitung server.
	code1 := enter(tarif.Car)
	eventually(t, "server mencatat kendaraan masuk", func() bool { s := session(code1)(); return s != nil && s.Status == "open" })
	clk.Add(1*time.Hour + 20*time.Minute)
	p1 := exit(code1)
	if p1.Amount != 9000 || p1.CalcOffline {
		t.Fatalf("tarif online salah: %+v", p1)
	}
	eventually(t, "server menutup sesi", func() bool { s := session(code1)(); return s != nil && s.Status == "closed" && s.Amount == 9000 })

	// Tiket yang sama dipindai lagi: server menolak.
	out.door.Input(perangkat.Input{Kind: perangkat.InScan, Code: code1})
	time.Sleep(300 * time.Millisecond)
	if out.phase() == pintu.PhaseAwaitingPayment || out.gate.Opens != 1 {
		t.Fatal("tiket bekas tidak boleh diterima")
	}

	// 2. Server mati (broker tetap jalan): pintu menghitung sendiri, event
	//    disimpan broker untuk server dan diproses saat server hidup lagi.
	code2 := enter(tarif.Motorcycle)
	eventually(t, "server mencatat motor masuk", func() bool { return session(code2)() != nil })
	srv.Announce(ctx, false)
	sc.Close()
	eventually(t, "pintu tahu server mati", func() bool { return !out.link.Online() })
	clk.Add(3 * time.Hour)
	p2 := exit(code2)
	if p2.Amount != 2000 || !p2.CalcOffline {
		t.Fatalf("tarif saat server mati salah: %+v", p2)
	}
	time.Sleep(500 * time.Millisecond)
	if s := session(code2)(); s.Status != "open" {
		t.Fatal("server mati tidak mungkin sudah menutup sesi")
	}
	if out.door.State().QueueLength == 0 {
		t.Fatal("selama server mati, data harus menunggu di antrean pintu")
	}
	sc = connectServer(t, ctx, url, srv, p)
	eventually(t, "event keluar diterima setelah server hidup", func() bool {
		s := session(code2)()
		return s != nil && s.Status == "closed" && s.Amount == 2000 && s.CalcOffline
	})

	// 3. Broker (internet) putus total: kedua pintu tetap jalan, lalu semua
	//    data tersinkron tanpa duplikat setelah tersambung.
	broker.Close()
	eventually(t, "pintu tahu sedang offline", func() bool { return !in.link.Online() && !out.link.Online() })
	code3 := enter(tarif.Car)
	clk.Add(10 * time.Minute) // masih masa gratis
	out.door.Input(perangkat.Input{Kind: perangkat.InPresence, Value: true})
	out.door.Input(perangkat.Input{Kind: perangkat.InScan, Code: code3})
	eventually(t, "palang keluar terbuka tanpa bayar (masa gratis)", func() bool { return out.gate.IsOpen() })
	out.door.Input(perangkat.Input{Kind: perangkat.InPassed})
	eventually(t, "palang keluar tertutup lagi", func() bool { return !out.gate.IsOpen() })
	code4 := enter(tarif.Car)
	clk.Add(2 * time.Hour)
	p4 := exit(code4)
	if p4.Amount != 9000 || !p4.CalcOffline {
		t.Fatalf("tarif offline salah: %+v", p4)
	}
	if in.door.State().QueueLength == 0 || out.door.State().QueueLength == 0 {
		t.Fatal("data harus menunggu di antrean selama offline")
	}

	broker, err = mqttx.StartBroker(addr)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "semua data tersinkron", func() bool {
		s3, s4 := session(code3)(), session(code4)()
		return s3 != nil && s3.Status == "closed" && s3.Amount == 0 && s3.Payment == "free" &&
			s4 != nil && s4.Status == "closed" && s4.Amount == 9000 && s4.EntryGate == "masuk-1"
	})
	eventually(t, "antrean pintu kosong", func() bool {
		return in.door.State().QueueLength == 0 && out.door.State().QueueLength == 0
	})

	from := clk.Now().Add(-24 * time.Hour)
	sum, err := st.Summarize(site, from, clk.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if sum.Entries != 4 || sum.Exits != 4 || sum.Cash != 9000+2000+9000 || sum.FreeCount != 1 || sum.OpenNow != 0 || sum.Flagged != 0 {
		t.Fatalf("ringkasan salah: %+v", sum)
	}
	_ = sc
}
