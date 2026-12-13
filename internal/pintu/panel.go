package pintu

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"parkir/internal/perangkat"
)

//go:embed panel.html
var panelHTML []byte

// Panel adalah layar lokal di pintu: layar operator (pintu keluar) dan,
// dalam mode simulasi, tombol untuk meniru sensor, tombol tiket dan
// pemindai. Dibuka di browser, misalnya http://localhost:8081.
type Panel struct {
	Door *Door
	// Sim mengaktifkan tombol simulasi perangkat.
	Sim bool
	// TicketDir adalah folder tiket simulasi dari pintu masuk, supaya tiket
	// bisa "dipindai" dengan satu klik di pintu keluar.
	TicketDir string
}

// Handler mengembalikan router HTTP panel.
func (p *Panel) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(panelHTML)
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"state": p.Door.State(), "sim": p.Sim, "tickets": p.tickets()})
	})
	mux.HandleFunc("POST /api/operator", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Action, Vehicle string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]string{"error": "isi tidak terbaca"})
			return
		}
		if err := p.Door.Operator(r.Context(), req.Action, req.Vehicle); err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"ok": "1"})
	})
	mux.HandleFunc("POST /api/sim", func(w http.ResponseWriter, r *http.Request) {
		if !p.Sim {
			writeJSON(w, 403, map[string]string{"error": "mode simulasi tidak aktif"})
			return
		}
		var in perangkat.Input
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
			writeJSON(w, 400, map[string]string{"error": "isi tidak terbaca"})
			return
		}
		p.Door.Input(in)
		writeJSON(w, 200, map[string]string{"ok": "1"})
	})
	return mux
}

type simTicket struct {
	Name string    `json:"name"`
	Code string    `json:"code"`
	At   time.Time `json:"at"`
}

// tickets membaca tiket simulasi terbaru dari folder tiket.
func (p *Panel) tickets() []simTicket {
	if !p.Sim || p.TicketDir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(p.TicketDir, "tiket-*.txt"))
	var out []simTicket
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		info, _ := os.Stat(f)
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "QR: ") {
				name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "tiket-"), ".txt")
				out = append(out, simTicket{Name: name, Code: strings.TrimPrefix(line, "QR: "), At: info.ModTime()})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
