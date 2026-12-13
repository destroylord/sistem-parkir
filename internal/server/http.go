package server

import (
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"time"

	"parkir/internal/tarif"
)

// HTTP menyediakan API admin dan halaman status sederhana. Dashboard
// lengkap (login per peran, operator, shift) dibuat di tahap berikutnya.
// Semua alamat memakai HTTP Basic: pengguna "admin", sandi = admin_token.
type HTTP struct {
	S        *Server
	Token    string
	Location *time.Location // zona waktu laporan (WIB)
}

// Handler mengembalikan router HTTP.
func (h *HTTP) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.page)
	mux.HandleFunc("GET /api/pintu", h.listDoors)
	mux.HandleFunc("PUT /api/pintu/{site}/{device}", h.putDoor)
	mux.HandleFunc("GET /api/tarif", h.listTariffs)
	mux.HandleFunc("PUT /api/tarif", h.putTariff)
	mux.HandleFunc("GET /api/sesi", h.listSessions)
	mux.HandleFunc("GET /api/ringkasan", h.summary)
	mux.HandleFunc("GET /api/transaksi.csv", h.csv)
	return h.auth(mux)
}

func (h *HTTP) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "admin" || subtle.ConstantTimeCompare([]byte(p), []byte(h.Token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="parkir"`)
			http.Error(w, "perlu login", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (h *HTTP) listDoors(w http.ResponseWriter, r *http.Request) {
	d, err := h.S.Store.Devices()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, d)
}

func (h *HTTP) putDoor(w http.ResponseWriter, r *http.Request) {
	var req DoorRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("isi bukan JSON yang sah: %w", err))
		return
	}
	c, err := h.S.SetDoor(r.Context(), r.PathValue("site"), r.PathValue("device"), req)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	writeJSON(w, 200, c)
}

func (h *HTTP) listTariffs(w http.ResponseWriter, r *http.Request) {
	t, err := h.S.Store.LatestTariffs()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, t)
}

func (h *HTTP) putTariff(w http.ResponseWriter, r *http.Request) {
	var p tarif.Profile
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeErr(w, 400, fmt.Errorf("isi bukan JSON yang sah: %w", err))
		return
	}
	saved, err := h.S.SetTariff(r.Context(), p)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	writeJSON(w, 200, saved)
}

func (h *HTTP) listSessions(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	list, err := h.S.Store.Sessions(r.URL.Query().Get("site"), r.URL.Query().Get("status"), limit)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, list)
}

// dayRange membaca ?tanggal=2026-12-12 (bawaan hari ini) dalam zona lokasi.
func (h *HTTP) dayRange(r *http.Request) (time.Time, time.Time, error) {
	loc := h.Location
	if loc == nil {
		loc = time.Local
	}
	day := time.Now().In(loc)
	if s := r.URL.Query().Get("tanggal"); s != "" {
		d, err := time.ParseInLocation("2006-01-02", s, loc)
		if err != nil {
			return day, day, fmt.Errorf("format tanggal harus YYYY-MM-DD")
		}
		day = d
	}
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	return from, from.AddDate(0, 0, 1), nil
}

func (h *HTTP) summary(w http.ResponseWriter, r *http.Request) {
	from, to, err := h.dayRange(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	sum, err := h.S.Store.Summarize(r.URL.Query().Get("site"), from, to)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, sum)
}

func (h *HTTP) csv(w http.ResponseWriter, r *http.Request) {
	from, to, err := h.dayRange(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	list, err := h.S.Store.Sessions(r.URL.Query().Get("site"), "closed", 100000)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	loc := from.Location()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="transaksi-%s.csv"`, from.Format("2006-01-02")))
	w.Write([]byte("\xEF\xBB\xBF")) // BOM supaya Excel membaca UTF-8
	cw := csv.NewWriter(w)
	cw.Comma = ';' // Excel berbahasa Indonesia memakai titik koma
	_ = cw.Write([]string{"No tiket", "Lokasi", "Kendaraan", "Pintu masuk", "Waktu masuk", "Pintu keluar", "Waktu keluar",
		"Tarif", "Bayar", "Tiket hilang", "Dihitung di pintu", "Catatan"})
	for _, x := range list {
		if x.ExitAt.Before(from) || !x.ExitAt.Before(to) {
			continue
		}
		entry := ""
		if !x.EntryAt.IsZero() {
			entry = x.EntryAt.In(loc).Format("2006-01-02 15:04:05")
		}
		_ = cw.Write([]string{x.ID, x.Site, vehicleLabel(x.Vehicle), x.EntryGate, entry, x.ExitGate,
			x.ExitAt.In(loc).Format("2006-01-02 15:04:05"), strconv.FormatInt(x.Amount, 10), paymentLabel(x.Payment),
			yesNo(x.LostTicket), yesNo(x.CalcOffline), x.Flag})
	}
	cw.Flush()
}

func paymentLabel(p string) string {
	switch p {
	case "cash":
		return "Tunai"
	case "free":
		return "Gratis"
	}
	return p
}

func yesNo(b bool) string {
	if b {
		return "ya"
	}
	return "tidak"
}

var pageTmpl = template.Must(template.New("p").Funcs(template.FuncMap{
	"kendaraan": vehicleLabel,
	"bayar":     paymentLabel,
	"rp": func(n int64) string {
		s := strconv.FormatInt(n, 10)
		out := ""
		for i, c := range s {
			if i > 0 && (len(s)-i)%3 == 0 {
				out += "."
			}
			out += string(c)
		}
		return "Rp " + out
	},
	"t": func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.In(wib).Format("02-01 15:04:05")
	},
}).Parse(`<!doctype html><html lang="id"><head><meta charset="utf-8">
<meta http-equiv="refresh" content="5"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Status parkir</title>
<style>
body{font-family:system-ui,sans-serif;margin:1.5rem;color:#1f2933;background:#f7f8fa}
h1{font-size:1.4rem}h2{font-size:1.1rem;margin-top:2rem}
table{border-collapse:collapse;width:100%;background:#fff}td,th{padding:.4rem .6rem;border-bottom:1px solid #e4e7eb;text-align:left;font-size:.9rem}
.k{display:inline-block;background:#fff;border:1px solid #e4e7eb;border-radius:8px;padding:.7rem 1rem;margin:.3rem .5rem .3rem 0}
.k b{display:block;font-size:1.3rem}.on{color:#1a7f37}.off{color:#b42318}.flag{color:#b42318}
</style></head><body>
<h1>Status parkir hari ini</h1>
<div>
<span class="k">Masuk<b>{{.Sum.Entries}}</b></span>
<span class="k">Keluar<b>{{.Sum.Exits}}</b></span>
<span class="k">Masih di dalam<b>{{.Sum.OpenNow}}</b></span>
<span class="k">Tunai<b>{{rp .Sum.Cash}}</b></span>
<span class="k">Tiket hilang<b>{{.Sum.LostCount}}</b></span>
<span class="k">Perlu dicek<b class="{{if .Sum.Flagged}}flag{{end}}">{{.Sum.Flagged}}</b></span>
</div>
<h2>Pintu</h2>
<table><tr><th>Pintu</th><th>Peran</th><th>Koneksi</th><th>Config</th><th>Antrean</th><th>Terakhir terlihat</th></tr>
{{range .Doors}}<tr><td>{{.Site}} / {{.Device}}</td><td>{{if .Config}}{{if eq .Config.Role "entry"}}Masuk{{else}}Keluar{{end}}{{end}}</td>
<td>{{if .Online}}<span class="on">tersambung</span>{{else}}<span class="off">terputus</span>{{end}}</td>
<td>{{if .Config}}versi {{.Config.Version}}{{end}}{{if .AckStatus}} ({{if eq .AckStatus "applied"}}dipakai{{else}}ditolak{{end}} v{{.AckVersion}}{{if .AckMessage}}: {{.AckMessage}}{{end}}){{end}}</td>
<td>{{if .Heartbeat}}{{.Heartbeat.QueueLength}}{{end}}</td><td>{{t .LastSeen}}</td></tr>{{end}}
</table>
<h2>Transaksi terakhir</h2>
<table><tr><th>No tiket</th><th>Kendaraan</th><th>Masuk</th><th>Keluar</th><th>Tarif</th><th>Bayar</th><th>Catatan</th></tr>
{{range .Closed}}<tr><td>{{.ID}}</td><td>{{kendaraan .Vehicle}}</td><td>{{t .EntryAt}} {{.EntryGate}}</td><td>{{t .ExitAt}} {{.ExitGate}}</td>
<td>{{rp .Amount}}</td><td>{{bayar .Payment}}</td><td class="flag">{{if .LostTicket}}tiket hilang {{end}}{{if .CalcOffline}}dihitung di pintu {{end}}{{.Flag}}</td></tr>{{end}}
</table>
<h2>Kendaraan di dalam</h2>
<table><tr><th>No tiket</th><th>Kendaraan</th><th>Masuk</th><th>Tarif</th></tr>
{{range .Open}}<tr><td>{{.ID}}</td><td>{{kendaraan .Vehicle}}</td><td>{{t .EntryAt}} {{.EntryGate}}</td><td>{{.TariffID}} v{{.TariffVersion}}</td></tr>{{end}}
</table>
<p><a href="/api/transaksi.csv">Unduh transaksi hari ini (CSV)</a></p>
</body></html>`))

var wib = time.FixedZone("WIB", 7*3600)

func (h *HTTP) page(w http.ResponseWriter, r *http.Request) {
	from, to, _ := h.dayRange(r)
	sum, _ := h.S.Store.Summarize("", from, to)
	doors, _ := h.S.Store.Devices()
	closed, _ := h.S.Store.Sessions("", "closed", 30)
	open, _ := h.S.Store.Sessions("", "open", 30)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.Execute(w, map[string]any{"Sum": sum, "Doors": doors, "Closed": closed, "Open": open})
}

func vehicleLabel(v string) string {
	switch v {
	case tarif.Car:
		return "Mobil"
	case tarif.Motorcycle:
		return "Motor"
	}
	return v
}
