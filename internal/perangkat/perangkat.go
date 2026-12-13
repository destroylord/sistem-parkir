// Package perangkat berisi antarmuka perangkat keras pintu (palang, printer,
// sensor, tombol, pemindai) beserta versi simulasinya dan driver aslinya.
//
// Pengendali pintu hanya melihat antarmuka di file ini, sehingga logika
// yang sama berjalan di laptop (simulasi) dan di Orange Pi (perangkat asli).
package perangkat

import "time"

// Gate adalah palang pintu.
type Gate interface {
	Open() error
	Close() error
}

// TicketPrint adalah isi tiket yang dicetak.
type TicketPrint struct {
	SiteName  string
	Gate      string
	SessionID string
	EntryAt   time.Time
	Vehicle   string // teks untuk dibaca orang, misalnya "Mobil"
	QR        string // isi QR bertanda tangan
	Footer    string
}

// Printer mencetak tiket.
type Printer interface {
	PrintTicket(t TicketPrint) error
}

// Jenis kejadian dari perangkat.
const (
	InPresence = "presence" // sensor kehadiran (Value: true = ada kendaraan)
	InPassed   = "passed"   // sensor lewat: kendaraan sudah melewati palang
	InButton   = "button"   // tombol tiket ditekan (Vehicle: car/motorcycle)
	InScan     = "scan"     // pemindai membaca QR (Code)
)

// Input adalah satu kejadian dari perangkat.
type Input struct {
	Kind    string
	Value   bool
	Vehicle string
	Code    string
}
