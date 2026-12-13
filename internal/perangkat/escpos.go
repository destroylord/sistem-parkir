package perangkat

import (
	"bytes"
	"fmt"
	"os"
	"sync"
)

// EscPosPrinter mencetak ke printer thermal 58mm yang memakai perintah
// ESC/POS, lewat berkas perangkat seperti /dev/usb/lp0.
// QR dibuat oleh printer sendiri (perintah GS ( k), jadi tidak perlu gambar.
//
// Belum diuji dengan printer asli. Jika printer tidak mendukung QR bawaan,
// ganti ke mode gambar raster di tahap berikutnya.
type EscPosPrinter struct {
	Device string
	mu     sync.Mutex
}

func (p *EscPosPrinter) PrintTicket(t TicketPrint) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := os.OpenFile(p.Device, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("printer tidak bisa dibuka: %w", err)
	}
	defer f.Close()
	_, err = f.Write(EscPosTicket(t))
	if err != nil {
		return fmt.Errorf("gagal menulis ke printer: %w", err)
	}
	return nil
}

// EscPosTicket menyusun byte ESC/POS untuk satu tiket.
func EscPosTicket(t TicketPrint) []byte {
	var b bytes.Buffer
	b.Write([]byte{0x1B, 0x40})       // ESC @ reset
	b.Write([]byte{0x1B, 0x61, 0x01}) // rata tengah
	if t.SiteName != "" {
		b.Write([]byte{0x1B, 0x45, 0x01}) // tebal
		b.WriteString(t.SiteName + "\n")
		b.Write([]byte{0x1B, 0x45, 0x00})
	}
	b.WriteString("TIKET PARKIR " + t.Vehicle + "\n")
	b.WriteString(t.EntryAt.Format("02-01-2006 15:04:05") + "\n")
	b.WriteString("Pintu " + t.Gate + "\n\n")

	// QR: model 2, ukuran modul 6, koreksi M.
	data := []byte(t.QR)
	b.Write([]byte{0x1D, 0x28, 0x6B, 0x04, 0x00, 0x31, 0x41, 0x32, 0x00})
	b.Write([]byte{0x1D, 0x28, 0x6B, 0x03, 0x00, 0x31, 0x43, 0x06})
	b.Write([]byte{0x1D, 0x28, 0x6B, 0x03, 0x00, 0x31, 0x45, 0x31})
	n := len(data) + 3
	b.Write([]byte{0x1D, 0x28, 0x6B, byte(n % 256), byte(n / 256), 0x31, 0x50, 0x30})
	b.Write(data)
	b.Write([]byte{0x1D, 0x28, 0x6B, 0x03, 0x00, 0x31, 0x51, 0x30}) // cetak QR

	b.WriteString("\n" + t.SessionID + "\n")
	if t.Footer != "" {
		b.WriteString(t.Footer + "\n")
	}
	b.WriteString("\n\n\n")
	b.Write([]byte{0x1D, 0x56, 0x42, 0x00}) // potong kertas (jika ada pemotong)
	return b.Bytes()
}
