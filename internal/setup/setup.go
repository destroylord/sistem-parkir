// Package setup berisi wizard config pertama kali untuk program pintu.
//
// Saat program pintu dijalankan dan berkas config belum ada (atau dengan
// -setup), program membuka halaman wizard di browser. Wizard menanyakan
// isian dasar (nama lokasi dan pintu, alamat server, sandi pintu, kunci
// tiket, pin GPIO, printer, pemindai), memeriksanya, lalu menyimpan berkas
// config. Setelah itu program langsung berjalan seperti biasa.
//
// Karena Orange Pi biasanya dipasang tanpa layar, wizard mendengarkan di
// jaringan lokal (bukan hanya 127.0.0.1) selama config belum disimpan.
// Supaya orang lain di jaringan yang sama tidak bisa mengisinya, halaman
// wizard meminta kode setup yang hanya tampil di layar/log Orange Pi.
// Setelah config tersimpan, wizard ditutup dan panel pintu kembali ke
// alamat di config (bawaan 127.0.0.1:8081).
package setup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"embed"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"parkir/internal/konfig"
	"parkir/internal/mqttx"
	"parkir/internal/perangkat"
)

//go:embed web/setup.html web/htmx.min.js
var web embed.FS

var page = template.Must(template.New("setup.html").Funcs(template.FuncMap{
	"args": func(label, name string, p perangkat.Pin) map[string]any {
		return map[string]any{"Label": label, "Name": name, "Pin": p}
	},
	"host": func(addr string) string {
		h, _, _ := net.SplitHostPort(addr)
		return h
	},
}).ParseFS(web, "web/setup.html"))

// MaxAttempts adalah jumlah kode salah sebelum kode setup diganti.
const MaxAttempts = 5

const cookieName = "parkir_setup"

// Options mengatur wizard.
type Options struct {
	// ConfigPath adalah berkas config yang akan ditulis.
	ConfigPath string
	// Existing diisi jika config sudah ada (dibuka dengan -setup). Sandi
	// dan kunci yang dikosongkan di form tetap memakai nilai lama.
	Existing *konfig.Local
	// Out menerima kode setup dan alamat wizard (bawaan os.Stderr).
	Out io.Writer
	// Devices mencari perangkat di board (bawaan SystemDevices).
	Devices Devices
	// Probe menguji sambungan MQTT (bawaan mqttx.Probe).
	Probe func(ctx context.Context, l konfig.Local) error
}

// Wizard adalah halaman setup.
type Wizard struct {
	o    Options
	done chan konfig.Local

	mu       sync.Mutex
	code     string
	failures int
	session  string
	saved    bool
}

// New membuat wizard dan kode setup pertama.
func New(o Options) *Wizard {
	if o.Out == nil {
		o.Out = os.Stderr
	}
	if o.Devices == nil {
		o.Devices = SystemDevices{}
	}
	if o.Probe == nil {
		o.Probe = probeMQTT
	}
	w := &Wizard{o: o, done: make(chan konfig.Local, 1)}
	w.code = newCode()
	return w
}

// Code mengembalikan kode setup yang berlaku.
func (w *Wizard) Code() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.code
}

// Done menerima config setelah tersimpan.
func (w *Wizard) Done() <-chan konfig.Local { return w.done }

// Run menjalankan wizard di alamat listen sampai config tersimpan, lalu
// menutupnya dan mengembalikan config itu.
func Run(ctx context.Context, listen string, o Options) (konfig.Local, error) {
	w := New(o)
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return konfig.Local{}, fmt.Errorf("wizard setup tidak bisa membuka %s: %w", listen, err)
	}
	srv := &http.Server{Handler: w.Handler(), ReadHeaderTimeout: 5 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	w.announce(ln.Addr())

	var l konfig.Local
	select {
	case l = <-w.done:
	case <-ctx.Done():
		err = ctx.Err()
	case err = <-errc:
	}
	c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(c)
	if err != nil {
		return konfig.Local{}, err
	}
	return l, nil
}

// announce mencetak alamat wizard dan kode setup.
func (w *Wizard) announce(addr net.Addr) {
	port := "8081"
	if a, ok := addr.(*net.TCPAddr); ok {
		port = strconv.Itoa(a.Port)
	}
	var urls []string
	host, _, _ := net.SplitHostPort(addr.String())
	if ip := net.ParseIP(host); ip != nil && !ip.IsUnspecified() {
		urls = append(urls, "http://"+net.JoinHostPort(host, port))
	} else {
		for _, ip := range lanAddresses() {
			urls = append(urls, "http://"+net.JoinHostPort(ip, port))
		}
		urls = append(urls, "http://localhost:"+port)
	}
	fmt.Fprintf(w.o.Out, "\n=== Setup pintu parkir ===\n")
	fmt.Fprintf(w.o.Out, "Config belum ada di %s.\n", w.o.ConfigPath)
	fmt.Fprintf(w.o.Out, "Buka salah satu alamat ini di browser (laptop/HP di jaringan yang sama):\n")
	for _, u := range urls {
		fmt.Fprintf(w.o.Out, "  %s\n", u)
	}
	fmt.Fprintf(w.o.Out, "Kode setup: %s\n\n", w.Code())
	slog.Info("wizard setup menunggu", "alamat", strings.Join(urls, " "))
}

func lanAddresses() []string {
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.To4() == nil || n.IP.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, n.IP.String())
	}
	return out
}

// newCode membuat kode 8 angka, ditampilkan sebagai 1234-5678.
func newCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		panic(err)
	}
	s := fmt.Sprintf("%08d", n.Int64())
	return s[:4] + "-" + s[4:]
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func normalizeCode(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Handler mengembalikan router HTTP wizard.
func (w *Wizard) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", w.index)
	mux.HandleFunc("GET /htmx.min.js", func(rw http.ResponseWriter, r *http.Request) {
		b, _ := web.ReadFile("web/htmx.min.js")
		rw.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		rw.Header().Set("Cache-Control", "max-age=86400")
		rw.Write(b)
	})
	mux.HandleFunc("POST /masuk", w.htmxOnly(w.login))
	mux.HandleFunc("GET /perangkat", w.authed(w.devices))
	mux.HandleFunc("GET /gpio", w.authed(w.gpio))
	mux.HandleFunc("POST /tes-mqtt", w.htmxOnly(w.authed(w.testMQTT)))
	mux.HandleFunc("POST /simpan", w.htmxOnly(w.authed(w.save)))
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hd := rw.Header()
		hd.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Cache-Control", "no-store")
		h.ServeHTTP(rw, r)
	})
}

// htmxOnly menolak POST yang tidak dikirim htmx. Halaman lain tidak bisa
// menambah header HX-Request pada form lintas situs, jadi ini mencegah
// situs lain mengirim form ke wizard lewat browser petugas.
func (w *Wizard) htmxOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("HX-Request") != "true" {
			http.Error(rw, "permintaan ditolak", http.StatusForbidden)
			return
		}
		h(rw, r)
	}
}

func (w *Wizard) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if !w.loggedIn(r) {
			rw.Header().Set("HX-Refresh", "true")
			http.Error(rw, "masukkan kode setup dulu", http.StatusUnauthorized)
			return
		}
		h(rw, r)
	}
}

func (w *Wizard) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.session != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(w.session)) == 1
}

func (w *Wizard) login(rw http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(rw, r.Body, 1024)
	got := normalizeCode(r.FormValue("kode"))
	w.mu.Lock()
	if w.saved {
		w.mu.Unlock()
		w.render(rw, "pesan", "Config sudah tersimpan. Wizard sudah ditutup.")
		return
	}
	want := normalizeCode(w.code)
	if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		w.failures++
		left := MaxAttempts - w.failures
		rotated := false
		if left <= 0 {
			w.code = newCode()
			w.failures = 0
			rotated = true
		}
		code := w.code
		w.mu.Unlock()
		if rotated {
			fmt.Fprintf(w.o.Out, "Kode setup salah %d kali. Kode baru: %s\n", MaxAttempts, code)
			slog.Warn("kode setup salah terlalu sering, kode diganti")
			w.render(rw, "salah", "Kode salah terlalu sering. Kode baru sudah tampil di layar Orange Pi.")
			return
		}
		w.render(rw, "salah", fmt.Sprintf("Kode salah. Sisa %d percobaan sebelum kode diganti.", left))
		return
	}
	w.session = randomToken()
	w.failures = 0
	tok := w.session
	w.mu.Unlock()
	http.SetCookie(rw, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 4 * 3600})
	rw.Header().Set("HX-Refresh", "true")
	rw.WriteHeader(http.StatusOK)
}

// view adalah isi halaman form. Sandi dan kunci tiket tidak pernah ikut.
type view struct {
	Path        string
	Editing     bool
	HasPassword bool
	HasKey      bool
	EnvKey      bool
	L           konfig.Local
	Chips       []Chip
	Serial      []string
	Printers    []string
	UserHint    string
	GOOS        string
}

func (w *Wizard) index(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	saved := w.saved
	w.mu.Unlock()
	if saved {
		w.render(rw, "page", map[string]any{"Saved": true})
		return
	}
	if !w.loggedIn(r) {
		w.render(rw, "page", map[string]any{"Login": true})
		return
	}
	w.render(rw, "page", map[string]any{"Form": w.formView()})
}

func (w *Wizard) formView() view {
	v := view{Path: w.o.ConfigPath, GOOS: runtime.GOOS, EnvKey: os.Getenv("PARKIR_TICKET_KEY") != ""}
	if w.o.Existing != nil {
		v.Editing = true
		v.L = *w.o.Existing
		v.HasPassword = v.L.MQTT.Password != ""
		v.HasKey = v.L.TicketKey != ""
	} else {
		v.L = w.defaults()
	}
	// Rahasia tidak pernah dikirim balik ke browser.
	v.L.MQTT.Password = ""
	v.L.TicketKey = ""
	v.L.ApplyDefaults()
	return v
}

func (w *Wizard) defaults() konfig.Local {
	var l konfig.Local
	l.DB = "data/pintu.db"
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		l.DB = "/var/lib/parkir/pintu.db"
	}
	l.Panel.Listen = "127.0.0.1:8081"
	l.Hardware.Mode = konfig.ModeSim
	if len(w.o.Devices.Chips()) > 0 {
		l.Hardware.Mode = konfig.ModeReal
	}
	l.Hardware.RelayPulseMs = 500
	l.Hardware.SensorActiveLow = true
	return l
}

func (w *Wizard) devices(rw http.ResponseWriter, r *http.Request) {
	w.render(rw, "perangkat", view{
		Chips:    w.o.Devices.Chips(),
		Serial:   w.o.Devices.Files(serialPatterns...),
		Printers: w.o.Devices.Files(printerPatterns...),
		GOOS:     runtime.GOOS,
	})
}

func (w *Wizard) gpio(rw http.ResponseWriter, r *http.Request) {
	chip := r.URL.Query().Get("chip")
	known := false
	for _, c := range w.o.Devices.Chips() {
		if c.Name == chip {
			known = true
		}
	}
	if !known {
		w.render(rw, "salah", "Chip GPIO tidak ditemukan.")
		return
	}
	lines, err := w.o.Devices.Lines(chip)
	if err != nil {
		w.render(rw, "salah", "Tidak bisa membaca "+chip+": "+err.Error())
		return
	}
	w.render(rw, "lines", map[string]any{"Chip": chip, "Lines": lines})
}

// fromForm menyusun config dari isian form. caPEM berisi sertifikat CA
// yang ditempel (jika ada).
func (w *Wizard) fromForm(rw http.ResponseWriter, r *http.Request) (l konfig.Local, caPEM string, errs []string) {
	r.Body = http.MaxBytesReader(rw, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		return l, "", []string{"isian form tidak terbaca"}
	}
	f := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	num := func(k, label string) int {
		s := f(k)
		if s == "" {
			return 0
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			errs = append(errs, label+" harus berupa angka")
		}
		return n
	}
	pin := func(k, label string) perangkat.Pin {
		chip := f(k + "_chip")
		if chip == "" {
			return perangkat.Pin{}
		}
		if f(k+"_line") == "" {
			errs = append(errs, label+": nomor line wajib diisi jika chip diisi")
		}
		return perangkat.Pin{Chip: chip, Offset: num(k+"_line", label)}
	}
	l.Site = f("site")
	l.Device = f("device")
	l.TicketKey = r.PostForm.Get("ticket_key") // spasi bisa bagian dari kunci
	l.DB = f("db")
	l.Panel.Listen = f("panel_listen")
	l.MQTT.URL = f("mqtt_url")
	l.MQTT.Username = f("mqtt_username")
	l.MQTT.Password = r.PostForm.Get("mqtt_password")
	l.MQTT.CAFile = f("ca_file")
	caPEM = f("ca_pem")
	l.Hardware.Mode = f("mode")
	if l.Hardware.Mode == konfig.ModeReal {
		l.Hardware.GateOpenPin = pin("gate_open", "Relay buka palang")
		l.Hardware.GateClosePin = pin("gate_close", "Relay tutup palang")
		l.Hardware.RelayActiveLow = f("relay_active_low") == "1"
		l.Hardware.RelayPulseMs = num("relay_pulse_ms", "Lama pulsa relay")
		l.Hardware.PresencePin = pin("presence", "Sensor kendaraan datang")
		l.Hardware.PassedPin = pin("passed", "Sensor kendaraan lewat")
		l.Hardware.SensorActiveLow = f("sensor_active_low") == "1"
		l.Hardware.ButtonPins.Car = pin("button_car", "Tombol tiket mobil")
		l.Hardware.ButtonPins.Motorcycle = pin("button_motorcycle", "Tombol tiket motor")
		l.Hardware.PrinterDevice = f("printer_device")
		l.Hardware.ScannerDevice = f("scanner_device")
	} else {
		l.Hardware.SimTicketDir = f("sim_ticket_dir")
	}
	if ex := w.o.Existing; ex != nil {
		if l.MQTT.Password == "" {
			l.MQTT.Password = ex.MQTT.Password
		}
		if l.TicketKey == "" {
			l.TicketKey = ex.TicketKey
		}
	}
	if caPEM != "" {
		if err := checkPEM([]byte(caPEM)); err != nil {
			errs = append(errs, "sertifikat CA yang ditempel: "+err.Error())
		}
	} else if l.MQTT.CAFile != "" {
		b, err := os.ReadFile(l.MQTT.CAFile)
		if err != nil {
			errs = append(errs, "berkas CA "+l.MQTT.CAFile+" tidak bisa dibaca")
		} else if err := checkPEM(b); err != nil {
			errs = append(errs, "berkas CA "+l.MQTT.CAFile+": "+err.Error())
		}
	}
	return l, caPEM, errs
}

func checkPEM(b []byte) error {
	if blk, _ := pem.Decode(b); blk == nil {
		return errors.New("bukan sertifikat PEM (harus diawali -----BEGIN CERTIFICATE-----)")
	}
	if !x509.NewCertPool().AppendCertsFromPEM(b) {
		return errors.New("tidak berisi sertifikat yang sah")
	}
	return nil
}

func (w *Wizard) caPath() string {
	return filepath.Join(filepath.Dir(w.o.ConfigPath), "ca.crt")
}

func (w *Wizard) testMQTT(rw http.ResponseWriter, r *http.Request) {
	l, caPEM, errs := w.fromForm(rw, r)
	if l.MQTT.URL == "" {
		errs = append(errs, "isi alamat server MQTT dulu")
	}
	if len(errs) > 0 {
		w.render(rw, "tes", map[string]any{"Errs": errs})
		return
	}
	if caPEM != "" {
		f, err := os.CreateTemp("", "parkir-ca-*.crt")
		if err != nil {
			w.render(rw, "tes", map[string]any{"Errs": []string{err.Error()}})
			return
		}
		defer os.Remove(f.Name())
		f.WriteString(caPEM)
		f.Close()
		l.MQTT.CAFile = f.Name()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := w.o.Probe(ctx, l); err != nil {
		w.render(rw, "tes", map[string]any{"Errs": []string{"Belum bisa tersambung: " + explainMQTT(err)}})
		return
	}
	w.render(rw, "tes", map[string]any{"OK": true})
}

func explainMQTT(err error) string {
	s := err.Error()
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "not authorized") || strings.Contains(low, "bad user name or password") || strings.Contains(low, "0x86") || strings.Contains(low, "0x87"):
		return "nama akun atau sandi pintu ditolak broker (" + s + ")"
	case strings.Contains(low, "certificate"):
		return "sertifikat TLS tidak cocok, periksa sertifikat CA (" + s + ")"
	case errors.Is(err, context.DeadlineExceeded):
		return "server tidak menjawab, periksa alamat, port dan internet"
	}
	return s
}

func (w *Wizard) save(rw http.ResponseWriter, r *http.Request) {
	l, caPEM, errs := w.fromForm(rw, r)
	if caPEM != "" {
		l.MQTT.CAFile = w.caPath()
	}
	if err := l.Validate(); err != nil {
		errs = append(errs, strings.Split(err.Error(), "; ")...)
	}
	if l.Real() {
		errs = append(errs, w.checkPins(l.Hardware)...)
	}
	if len(errs) > 0 {
		w.render(rw, "hasil", map[string]any{"Errs": errs})
		return
	}
	if err := os.MkdirAll(filepath.Dir(l.DB), 0o755); err != nil {
		w.render(rw, "hasil", map[string]any{"Errs": []string{"folder database tidak bisa dibuat: " + err.Error()}})
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.saved {
		w.render(rw, "pesan", "Config sudah tersimpan.")
		return
	}
	if caPEM != "" {
		if err := writeCA(l.MQTT.CAFile, caPEM); err != nil {
			w.render(rw, "hasil", map[string]any{"Errs": []string{"sertifikat CA tidak bisa disimpan: " + err.Error()}})
			return
		}
	}
	if err := konfig.SaveLocal(w.o.ConfigPath, l); err != nil {
		w.render(rw, "hasil", map[string]any{"Errs": []string{"config tidak bisa disimpan: " + err.Error()}})
		return
	}
	w.saved = true
	w.session = ""
	slog.Info("config pintu tersimpan", "berkas", w.o.ConfigPath)
	w.render(rw, "hasil", map[string]any{"OK": true, "Path": w.o.ConfigPath, "Panel": l.Panel.Listen,
		"Site": l.Site, "Device": l.Device, "Real": l.Real()})
	w.done <- l
}

// writeCA menyimpan sertifikat CA yang ditempel. Sertifikat CA bukan
// rahasia, jadi boleh dibaca semua (0644).
func writeCA(path, caPEM string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.TrimSpace(caPEM)+"\n"), 0o644)
}

// checkPins memastikan setiap pin ada di board dan tidak sedang dipakai
// program lain. Hanya membaca info line; tidak ada pin yang diubah.
func (w *Wizard) checkPins(hw konfig.Hardware) []string {
	chips := map[string]Chip{}
	for _, c := range w.o.Devices.Chips() {
		chips[c.Name] = c
	}
	if len(chips) == 0 {
		return []string{"tidak ada chip GPIO di perangkat ini; pakai mode simulasi atau jalankan wizard di Orange Pi"}
	}
	var errs []string
	lines := map[string][]Line{}
	for _, p := range []struct {
		name string
		pin  perangkat.Pin
	}{
		{"relay buka palang", hw.GateOpenPin}, {"relay tutup palang", hw.GateClosePin},
		{"sensor kendaraan datang", hw.PresencePin}, {"sensor kendaraan lewat", hw.PassedPin},
		{"tombol tiket mobil", hw.ButtonPins.Car}, {"tombol tiket motor", hw.ButtonPins.Motorcycle},
	} {
		if !p.pin.Valid() {
			continue
		}
		name := strings.TrimPrefix(p.pin.Chip, "/dev/")
		c, ok := chips[name]
		if !ok {
			errs = append(errs, p.name+": "+name+" tidak ada di board ini")
			continue
		}
		if p.pin.Offset >= c.Lines {
			errs = append(errs, fmt.Sprintf("%s: %s hanya punya line 0 sampai %d", p.name, name, c.Lines-1))
			continue
		}
		if _, ok := lines[name]; !ok {
			ls, err := w.o.Devices.Lines(name)
			if err != nil {
				errs = append(errs, p.name+": "+err.Error())
				continue
			}
			lines[name] = ls
		}
		for _, li := range lines[name] {
			if li.Offset == p.pin.Offset && li.Used {
				who := li.Consumer
				if who == "" {
					who = "sistem"
				}
				errs = append(errs, fmt.Sprintf("%s: %s line %d sedang dipakai (%s)", p.name, name, p.pin.Offset, who))
			}
		}
	}
	return errs
}

func (w *Wizard) render(rw http.ResponseWriter, name string, data any) {
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.ExecuteTemplate(rw, name, data); err != nil {
		slog.Error("halaman setup gagal", "err", err)
	}
}

func probeMQTT(ctx context.Context, l konfig.Local) error {
	return mqttx.Probe(ctx, mqttx.Options{
		URL: l.MQTT.URL, ClientID: "pintu-" + l.Site + "-" + l.Device,
		Username: l.MQTT.Username, Password: l.MQTT.Password, CAFile: l.MQTT.CAFile,
	})
}
