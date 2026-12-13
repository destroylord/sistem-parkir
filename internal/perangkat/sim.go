package perangkat

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	qrcode "github.com/skip2/go-qrcode"
)

// SimGate mencatat buka/tutup palang tanpa perangkat asli.
type SimGate struct {
	mu     sync.Mutex
	open   bool
	Opens  int
	Closes int
}

func (g *SimGate) Open() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open = true
	g.Opens++
	slog.Info("[simulasi] palang TERBUKA")
	return nil
}

func (g *SimGate) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open = false
	g.Closes++
	slog.Info("[simulasi] palang TERTUTUP")
	return nil
}

// IsOpen dipakai panel simulasi dan tes.
func (g *SimGate) IsOpen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

// SimPrinter menyimpan tiket sebagai gambar PNG dan teks, dan mengingat
// tiket terakhir supaya bisa "dipindai" di pintu keluar simulasi.
type SimPrinter struct {
	Dir string // folder tiket; kosong = tidak menyimpan berkas

	mu      sync.Mutex
	printed []TicketPrint
	Fail    error // diisi tes untuk meniru printer error
}

func (p *SimPrinter) PrintTicket(t TicketPrint) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Fail != nil {
		return p.Fail
	}
	p.printed = append(p.printed, t)
	if p.Dir != "" {
		if err := os.MkdirAll(p.Dir, 0o755); err != nil {
			return err
		}
		base := filepath.Join(p.Dir, "tiket-"+t.SessionID)
		if err := qrcode.WriteFile(t.QR, qrcode.Medium, 384, base+".png"); err != nil {
			return err
		}
		if err := os.WriteFile(base+".txt", []byte(TicketText(t)+"\nQR: "+t.QR+"\n"), 0o644); err != nil {
			return err
		}
		slog.Info("[simulasi] tiket dicetak", "berkas", base+".png")
	} else {
		slog.Info("[simulasi] tiket dicetak", "sesi", t.SessionID)
	}
	return nil
}

// Printed mengembalikan salinan semua tiket yang sudah dicetak.
func (p *SimPrinter) Printed() []TicketPrint {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]TicketPrint(nil), p.printed...)
}

// TicketText adalah teks yang tercetak di atas dan bawah QR.
func TicketText(t TicketPrint) string {
	var b strings.Builder
	if t.SiteName != "" {
		fmt.Fprintf(&b, "%s\n", t.SiteName)
	}
	fmt.Fprintf(&b, "TIKET PARKIR %s\n", strings.ToUpper(t.Vehicle))
	fmt.Fprintf(&b, "Masuk : %s\n", t.EntryAt.Format("02-01-2006 15:04:05"))
	fmt.Fprintf(&b, "Pintu : %s\n", t.Gate)
	fmt.Fprintf(&b, "No    : %s\n", t.SessionID)
	if t.Footer != "" {
		fmt.Fprintf(&b, "%s\n", t.Footer)
	}
	return b.String()
}
