package setup

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"parkir/internal/konfig"
	"parkir/internal/perangkat"
)

const (
	secretPass = "sandi-pintu-RAHASIA-123"
	secretKey  = "kunci-tiket-RAHASIA-abcdef"
)

type fakeDevices struct{}

func (fakeDevices) Chips() []Chip {
	return []Chip{{Name: "gpiochip0", Label: "rockchip-gpio0", Lines: 32}, {Name: "gpiochip1", Label: "rockchip-gpio1", Lines: 32}}
}

func (fakeDevices) Lines(chip string) ([]Line, error) {
	out := make([]Line, 32)
	for i := range out {
		out[i] = Line{Offset: i, Name: "GPIO" + chip[len(chip)-1:]}
	}
	if chip == "gpiochip0" {
		out[5].Used, out[5].Consumer = true, "led"
	}
	return out, nil
}

func (fakeDevices) Files(patterns ...string) []string {
	var out []string
	for _, p := range patterns {
		switch p {
		case "/dev/ttyACM*":
			out = append(out, "/dev/ttyACM0")
		case "/dev/usb/lp*":
			out = append(out, "/dev/usb/lp0")
		}
	}
	return out
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type harness struct {
	t    *testing.T
	w    *Wizard
	srv  *httptest.Server
	c    *http.Client
	out  *syncBuf
	path string
}

func newHarness(t *testing.T, existing *konfig.Local) *harness {
	t.Helper()
	h := &harness{t: t, out: &syncBuf{}, path: filepath.Join(t.TempDir(), "etc", "pintu.json")}
	h.w = New(Options{ConfigPath: h.path, Existing: existing, Out: h.out, Devices: fakeDevices{},
		Probe: func(ctx context.Context, l konfig.Local) error {
			if l.MQTT.Password != secretPass {
				return errors.New("server refused connection: bad user name or password")
			}
			return nil
		}})
	h.srv = httptest.NewServer(h.w.Handler())
	t.Cleanup(h.srv.Close)
	jar, _ := cookiejar.New(nil)
	h.c = &http.Client{Jar: jar}
	return h
}

func (h *harness) do(method, path string, form url.Values, htmx bool) (int, http.Header, string) {
	h.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	res, err := h.c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(b)
}

func (h *harness) login() {
	h.t.Helper()
	code, hdr, _ := h.do("POST", "/masuk", url.Values{"kode": {h.w.Code()}}, true)
	if code != 200 || hdr.Get("HX-Refresh") != "true" {
		h.t.Fatalf("login gagal: %d %v", code, hdr)
	}
}

func validForm(t *testing.T) url.Values {
	return url.Values{
		"site": {"mall-a"}, "device": {"masuk-1"},
		"mqtt_url": {"tls://parkir.contoh.id:8883"}, "mqtt_username": {"mall-a-masuk-1"}, "mqtt_password": {secretPass},
		"ticket_key": {secretKey}, "db": {filepath.Join(t.TempDir(), "pintu.db")}, "panel_listen": {"127.0.0.1:8081"},
		"mode": {"real"}, "gate_open_chip": {"gpiochip1"}, "gate_open_line": {"0"},
		"presence_chip": {"gpiochip1"}, "presence_line": {"1"}, "sensor_active_low": {"1"},
		"button_car_chip": {"gpiochip1"}, "button_car_line": {"3"},
		"relay_pulse_ms": {"500"}, "printer_device": {"/dev/usb/lp0"},
	}
}

func TestLoginRequired(t *testing.T) {
	h := newHarness(t, nil)
	_, _, body := h.do("GET", "/", nil, false)
	if !strings.Contains(body, "Masukkan kode setup") || strings.Contains(body, `name="site"`) {
		t.Fatal("halaman awal harus meminta kode, bukan menampilkan form")
	}
	for _, p := range []string{"/simpan", "/tes-mqtt"} {
		if code, _, _ := h.do("POST", p, validForm(t), true); code != http.StatusUnauthorized {
			t.Errorf("%s tanpa kode: %d, ingin 401", p, code)
		}
	}
	if code, _, _ := h.do("GET", "/perangkat", nil, true); code != http.StatusUnauthorized {
		t.Errorf("/perangkat tanpa kode: %d", code)
	}
	if _, err := os.Stat(h.path); !os.IsNotExist(err) {
		t.Fatal("config tidak boleh tertulis tanpa kode")
	}
}

func TestPostWithoutHTMXHeaderRejected(t *testing.T) {
	h := newHarness(t, nil)
	if code, _, _ := h.do("POST", "/masuk", url.Values{"kode": {h.w.Code()}}, false); code != http.StatusForbidden {
		t.Fatalf("POST tanpa HX-Request: %d, ingin 403", code)
	}
	h.login()
	if code, _, _ := h.do("POST", "/simpan", validForm(t), false); code != http.StatusForbidden {
		t.Fatalf("simpan tanpa HX-Request: %d, ingin 403", code)
	}
}

func TestWrongCodeRotates(t *testing.T) {
	h := newHarness(t, nil)
	first := h.w.Code()
	if !regexp.MustCompile(`^\d{4}-\d{4}$`).MatchString(first) {
		t.Fatalf("bentuk kode %q", first)
	}
	wrong := "0000-0000"
	if wrong == first {
		wrong = "1111-1111"
	}
	for i := 0; i < MaxAttempts-1; i++ {
		_, _, body := h.do("POST", "/masuk", url.Values{"kode": {wrong}}, true)
		if !strings.Contains(body, "Kode salah") {
			t.Fatalf("percobaan %d: %s", i, body)
		}
	}
	if h.w.Code() != first {
		t.Fatal("kode berganti terlalu cepat")
	}
	_, _, body := h.do("POST", "/masuk", url.Values{"kode": {wrong}}, true)
	if !strings.Contains(body, "Kode baru") || h.w.Code() == first {
		t.Fatalf("kode harus diganti setelah %d kali salah: %s", MaxAttempts, body)
	}
	if !strings.Contains(h.out.String(), h.w.Code()) {
		t.Fatal("kode baru harus dicetak ke layar")
	}
	// Kode lama tidak berlaku lagi.
	if _, hdr, _ := h.do("POST", "/masuk", url.Values{"kode": {first}}, true); hdr.Get("HX-Refresh") == "true" {
		t.Fatal("kode lama masih diterima")
	}
	// Kode tanpa tanda hubung juga diterima.
	if _, hdr, _ := h.do("POST", "/masuk", url.Values{"kode": {strings.ReplaceAll(h.w.Code(), "-", "")}}, true); hdr.Get("HX-Refresh") != "true" {
		t.Fatal("kode tanpa tanda hubung ditolak")
	}
}

func TestSaveNewConfig(t *testing.T) {
	h := newHarness(t, nil)
	h.login()
	_, _, page := h.do("GET", "/", nil, false)
	if !strings.Contains(page, `name="site"`) || !strings.Contains(page, `src="/htmx.min.js"`) {
		t.Fatal("form tidak tampil setelah kode benar")
	}
	if strings.Contains(page, "https://") {
		t.Fatal("halaman tidak boleh memuat apa pun dari internet")
	}

	bad := validForm(t)
	bad.Set("ticket_key", "pendek")
	bad.Set("presence_chip", "gpiochip0")
	bad.Set("presence_line", "5")
	bad.Set("button_car_chip", "gpiochip9")
	_, _, body := h.do("POST", "/simpan", bad, true)
	for _, want := range []string{"kunci tiket minimal", "sedang dipakai (led)", "gpiochip9 tidak ada"} {
		if !strings.Contains(body, want) {
			t.Errorf("ingin pesan %q, dapat %s", want, body)
		}
	}
	if strings.Contains(body, secretPass) {
		t.Fatal("sandi dikirim balik ke browser")
	}
	if _, err := os.Stat(h.path); !os.IsNotExist(err) {
		t.Fatal("config tidak sah tidak boleh tersimpan")
	}

	dbDir := filepath.Join(t.TempDir(), "var", "lib", "parkir")
	f := validForm(t)
	f.Set("db", filepath.Join(dbDir, "pintu.db"))
	_, _, body = h.do("POST", "/simpan", f, true)
	if !strings.Contains(body, "Config tersimpan") {
		t.Fatalf("simpan gagal: %s", body)
	}
	if strings.Contains(body, secretPass) || strings.Contains(body, secretKey) {
		t.Fatal("rahasia tampil di halaman setelah disimpan")
	}
	info, err := os.Stat(h.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("izin config %o, ingin 600", info.Mode().Perm())
	}
	if _, err := os.Stat(dbDir); err != nil {
		t.Fatal("folder database belum dibuat")
	}
	var got konfig.Local
	select {
	case got = <-h.w.Done():
	case <-time.After(time.Second):
		t.Fatal("wizard tidak selesai")
	}
	onDisk, err := konfig.LoadLocal(h.path)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk != got {
		t.Fatalf("isi berkas berbeda dengan hasil wizard")
	}
	want := perangkat.Pin{Chip: "gpiochip1", Offset: 3}
	if got.MQTT.Password != secretPass || got.TicketKey != secretKey || got.Hardware.ButtonPins.Car != want ||
		!got.Hardware.SensorActiveLow || got.Hardware.RelayActiveLow || got.Hardware.GateClosePin.Valid() {
		t.Fatalf("isi config salah: %+v", got)
	}

	// Setelah tersimpan, wizard tidak menerima apa pun lagi.
	_, _, body = h.do("POST", "/simpan", f, true)
	if strings.Contains(body, "Config tersimpan") {
		t.Fatal("wizard masih menerima simpan kedua")
	}
	_, _, body = h.do("POST", "/masuk", url.Values{"kode": {h.w.Code()}}, true)
	if !strings.Contains(body, "sudah tersimpan") {
		t.Fatalf("login setelah selesai: %s", body)
	}
}

func TestEditKeepsSecretsHidden(t *testing.T) {
	var ex konfig.Local
	ex.Site, ex.Device, ex.DB = "mall-a", "keluar-1", "data/pintu.db"
	ex.TicketKey = secretKey
	ex.MQTT = konfig.LocalMQTT{URL: "tls://parkir.contoh.id:8883", Username: "mall-a-keluar-1", Password: secretPass}
	ex.Hardware.Mode = konfig.ModeSim
	h := newHarness(t, &ex)
	h.login()
	_, _, page := h.do("GET", "/", nil, false)
	if strings.Contains(page, secretPass) || strings.Contains(page, secretKey) {
		t.Fatal("halaman edit menampilkan rahasia")
	}
	if !strings.Contains(page, `value="keluar-1"`) || !strings.Contains(page, "tersimpan, kosongkan jika tidak diganti") {
		t.Fatal("isian lama tidak tampil")
	}

	f := url.Values{"site": {"mall-a"}, "device": {"keluar-2"}, "mqtt_url": {ex.MQTT.URL},
		"mqtt_username": {"mall-a-keluar-2"}, "db": {filepath.Join(t.TempDir(), "pintu.db")}, "mode": {"sim"}}
	// Tes sambungan memakai sandi lama jika isiannya kosong.
	_, _, body := h.do("POST", "/tes-mqtt", f, true)
	if !strings.Contains(body, "Tersambung") {
		t.Fatalf("tes sambungan: %s", body)
	}
	_, _, body = h.do("POST", "/simpan", f, true)
	if !strings.Contains(body, "Config tersimpan") {
		t.Fatalf("simpan: %s", body)
	}
	got := <-h.w.Done()
	if got.Device != "keluar-2" || got.MQTT.Password != secretPass || got.TicketKey != secretKey {
		t.Fatalf("rahasia lama hilang atau isian baru tidak terpakai: %+v", got)
	}
}

func TestMQTTTestReportsFailure(t *testing.T) {
	h := newHarness(t, nil)
	h.login()
	f := validForm(t)
	f.Set("mqtt_password", "salah")
	_, _, body := h.do("POST", "/tes-mqtt", f, true)
	if !strings.Contains(body, "ditolak broker") {
		t.Fatalf("pesan gagal: %s", body)
	}
	f.Set("mqtt_url", "")
	_, _, body = h.do("POST", "/tes-mqtt", f, true)
	if !strings.Contains(body, "isi alamat server MQTT") {
		t.Fatalf("tanpa alamat: %s", body)
	}
}

func testCA(t *testing.T) string {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "parkir-ca"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestPastedCA(t *testing.T) {
	h := newHarness(t, nil)
	h.login()
	f := validForm(t)
	f.Set("mode", "sim")
	f.Set("ca_pem", "bukan sertifikat")
	_, _, body := h.do("POST", "/simpan", f, true)
	if !strings.Contains(body, "bukan sertifikat PEM") {
		t.Fatalf("CA rusak harus ditolak: %s", body)
	}
	f.Set("ca_pem", testCA(t))
	_, _, body = h.do("POST", "/simpan", f, true)
	if !strings.Contains(body, "Config tersimpan") {
		t.Fatalf("simpan dengan CA: %s", body)
	}
	got := <-h.w.Done()
	wantCA := filepath.Join(filepath.Dir(h.path), "ca.crt")
	if got.MQTT.CAFile != wantCA {
		t.Fatalf("ca_file %q, ingin %q", got.MQTT.CAFile, wantCA)
	}
	b, err := os.ReadFile(wantCA)
	if err != nil || checkPEM(b) != nil {
		t.Fatalf("ca.crt tidak tersimpan dengan benar: %v", err)
	}
	if got.Hardware.GateOpenPin.Valid() {
		t.Fatal("pin tidak boleh tersimpan di mode simulasi")
	}
}

func TestDeviceListing(t *testing.T) {
	h := newHarness(t, nil)
	h.login()
	_, _, body := h.do("GET", "/perangkat", nil, true)
	for _, want := range []string{"gpiochip1 (rockchip-gpio1, 32 line)", "/dev/ttyACM0", "/dev/usb/lp0", `<datalist id="dl-chips">`} {
		if !strings.Contains(body, want) {
			t.Errorf("daftar perangkat tidak berisi %q", want)
		}
	}
	_, _, body = h.do("GET", "/gpio?chip=gpiochip0", nil, true)
	if !strings.Contains(body, "dipakai oleh led") {
		t.Errorf("daftar line: %s", body)
	}
	_, _, body = h.do("GET", "/gpio?chip=..%2Fetc%2Fpasswd", nil, true)
	if !strings.Contains(body, "tidak ditemukan") {
		t.Errorf("chip asing harus ditolak: %s", body)
	}
}

func TestHTMXEmbedded(t *testing.T) {
	h := newHarness(t, nil)
	code, hdr, body := h.do("GET", "/htmx.min.js", nil, false)
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/javascript") || !strings.Contains(body, "htmx") || len(body) < 10000 {
		t.Fatalf("htmx tidak tersedia: %d %s", code, hdr.Get("Content-Type"))
	}
	if !strings.Contains(hdr.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatal("header keamanan hilang")
	}
}

// TestRunFullFlow menjalankan wizard di port sungguhan dan memastikan Run
// mengembalikan config setelah disimpan lalu menutup servernya.
func TestRunFullFlow(t *testing.T) {
	out := &syncBuf{}
	path := filepath.Join(t.TempDir(), "pintu.json")
	type result struct {
		l   konfig.Local
		err error
	}
	resc := make(chan result, 1)
	go func() {
		l, err := Run(context.Background(), "127.0.0.1:0", Options{ConfigPath: path, Out: out, Devices: fakeDevices{},
			Probe: func(context.Context, konfig.Local) error { return nil }})
		resc <- result{l, err}
	}()
	addrRe := regexp.MustCompile(`http://127\.0\.0\.1:\d+`)
	codeRe := regexp.MustCompile(`Kode setup: (\d{4}-\d{4})`)
	var base, code string
	for i := 0; i < 100 && (base == "" || code == ""); i++ {
		time.Sleep(20 * time.Millisecond)
		s := out.String()
		base = addrRe.FindString(s)
		if m := codeRe.FindStringSubmatch(s); m != nil {
			code = m[1]
		}
	}
	if base == "" || code == "" {
		t.Fatalf("alamat atau kode tidak tercetak: %q", out.String())
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	post := func(p string, f url.Values) string {
		req, _ := http.NewRequest("POST", base+p, strings.NewReader(f.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	post("/masuk", url.Values{"kode": {code}})
	f := validForm(t)
	f.Set("mode", "sim")
	f.Set("db", filepath.Join(t.TempDir(), "pintu.db"))
	if body := post("/simpan", f); !strings.Contains(body, "Config tersimpan") {
		t.Fatalf("simpan: %s", body)
	}
	select {
	case r := <-resc:
		if r.err != nil || r.l.Device != "masuk-1" {
			t.Fatalf("hasil Run: %+v %v", r.l, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run tidak selesai setelah config tersimpan")
	}
	if _, err := http.Get(base + "/"); err == nil {
		t.Fatal("wizard masih mendengarkan setelah selesai")
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, "127.0.0.1:0", Options{ConfigPath: filepath.Join(t.TempDir(), "x.json"), Out: io.Discard, Devices: fakeDevices{}})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run tidak berhenti")
	}
}
