// Package pesan berisi nama topik MQTT dan bentuk pesan antara pintu dan server.
package pesan

import (
	"fmt"
	"time"
)

// Awalan topik: parkir/v1/{site}/dev/{device}/...
func DeviceTopic(site, device, leaf string) string {
	return fmt.Sprintf("parkir/v1/%s/dev/%s/%s", site, device, leaf)
}

// Daun topik per perangkat.
const (
	LeafConfig    = "config"
	LeafConfigAck = "config/ack"
	LeafReq       = "req"
	LeafRes       = "res"
	LeafEvent     = "event"
	LeafStatus    = "status"
	LeafHeartbeat = "heartbeat"
)

// Langganan server untuk semua lokasi dan perangkat.
const (
	// ServerStatus adalah status server pusat (retained). Pintu hanya
	// mengirim antrean saat server online, supaya data tidak hilang jika
	// broker baru hidup lagi dan server belum berlangganan.
	ServerStatus = "parkir/v1/server/status"

	SubAllEvents    = "parkir/v1/+/dev/+/event"
	SubAllReq       = "parkir/v1/+/dev/+/req"
	SubAllConfigAck = "parkir/v1/+/dev/+/config/ack"
	SubAllStatus    = "parkir/v1/+/dev/+/status"
	SubAllHeartbeat = "parkir/v1/+/dev/+/heartbeat"
)

// Jenis event.
const (
	EventEntry = "entry" // kendaraan masuk, tiket dicetak
	EventExit  = "exit"  // kendaraan keluar, sudah bayar
	EventGate  = "gate"  // palang buka atau tutup
	EventError = "error" // kesalahan perangkat
)

// Event dikirim pintu ke server. ID unik dipakai server untuk menolak
// pesan yang sudah pernah diproses (dikirim ulang setelah offline).
type Event struct {
	ID      string    `json:"id"`
	Type    string    `json:"type"`
	Site    string    `json:"site"`
	Device  string    `json:"device"`
	At      time.Time `json:"at"`
	Offline bool      `json:"offline"` // dibuat saat pintu tidak tersambung ke server
	Entry   *Entry    `json:"entry,omitempty"`
	Exit    *Exit     `json:"exit,omitempty"`
	Gate    *Gate     `json:"gate,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// Entry adalah data kendaraan masuk.
type Entry struct {
	SessionID     string    `json:"session_id"`
	EntryAt       time.Time `json:"entry_at"`
	Vehicle       string    `json:"vehicle"`
	TariffID      string    `json:"tariff_id"`
	TariffVersion int       `json:"tariff_version"`
	Plate         string    `json:"plate,omitempty"`
	Method        string    `json:"method"` // qr_ticket
}

// Exit adalah data kendaraan keluar dan pembayarannya.
type Exit struct {
	SessionID     string    `json:"session_id"`
	EntryAt       time.Time `json:"entry_at"`
	EntryGate     string    `json:"entry_gate"`
	ExitAt        time.Time `json:"exit_at"`
	Vehicle       string    `json:"vehicle"`
	TariffID      string    `json:"tariff_id"`
	TariffVersion int       `json:"tariff_version"`
	Amount        int64     `json:"amount"`
	Payment       string    `json:"payment"` // cash, free
	LostTicket    bool      `json:"lost_ticket,omitempty"`
	Plate         string    `json:"plate,omitempty"`
	Operator      string    `json:"operator,omitempty"`
	CalcOffline   bool      `json:"calc_offline"` // tarif dihitung di pintu, bukan di server
}

// Gate adalah perubahan palang.
type Gate struct {
	Action string `json:"action"` // open, close
	Reason string `json:"reason"`
}

// Jenis permintaan req/res.
const (
	ReqCheckout = "checkout"
)

// Request dikirim pintu dan dijawab server lewat topik res.
type Request struct {
	ID     string    `json:"id"`
	Type   string    `json:"type"`
	At     time.Time `json:"at"`
	Ticket string    `json:"ticket"` // isi QR apa adanya
}

// Status hasil checkout.
const (
	CheckoutOK      = "ok"
	CheckoutUsed    = "used"    // tiket sudah dipakai keluar
	CheckoutInvalid = "invalid" // tanda tangan salah
	CheckoutError   = "error"   // server tidak bisa menghitung, pintu menghitung sendiri
)

// Response adalah jawaban server.
type Response struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	Message  string    `json:"message,omitempty"`
	Amount   int64     `json:"amount"`
	ExitAt   time.Time `json:"exit_at"`
	Note     string    `json:"note,omitempty"`
	ClosedAt time.Time `json:"closed_at,omitempty"`
}

// ConfigAck adalah laporan pintu setelah menerima config.
type ConfigAck struct {
	Version int    `json:"version"`
	Status  string `json:"status"` // applied, rejected
	Message string `json:"message,omitempty"`
}

// Heartbeat dikirim berkala.
type Heartbeat struct {
	At            time.Time `json:"at"`
	AppVersion    string    `json:"app_version"`
	ConfigVersion int       `json:"config_version"`
	QueueLength   int       `json:"queue_length"`
	State         string    `json:"state"`
}

// Status perangkat (retained, offline dikirim lewat Last Will).
type Status struct {
	Online bool      `json:"online"`
	At     time.Time `json:"at"`
}
