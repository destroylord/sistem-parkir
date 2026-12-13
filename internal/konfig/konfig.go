// Package konfig berisi config pintu yang dikirim dari server lewat MQTT,
// beserta pemeriksaannya. Server memeriksa sebelum mengirim, dan pintu
// memeriksa ulang sebelum memakai.
package konfig

import (
	"errors"
	"fmt"
	"strings"

	"parkir/internal/tarif"
)

// Peran pintu.
const (
	RoleEntry = "entry"
	RoleExit  = "exit"
)

// Metode masuk/keluar dan bayar.
const (
	MethodQRTicket   = "qr_ticket"
	MethodRFIDMember = "rfid_member"
	MethodEmoney     = "emoney"
	MethodANPRMember = "anpr_member"

	PayCash   = "cash"
	PayQRIS   = "qris"
	PayEmoney = "emoney"
)

// Yang sudah tersedia di tahap pertama. Pilihan lain ada di skema,
// tetapi ditolak sampai fiturnya siap.
var (
	availableMethods  = map[string]bool{MethodQRTicket: true}
	knownMethods      = map[string]bool{MethodQRTicket: true, MethodRFIDMember: true, MethodEmoney: true, MethodANPRMember: true}
	availablePayments = map[string]bool{PayCash: true}
	knownPayments     = map[string]bool{PayCash: true, PayQRIS: true, PayEmoney: true}
)

// Door adalah config satu pintu.
type Door struct {
	Version        int           `json:"version"`
	Site           string        `json:"site"`
	Device         string        `json:"device"`
	Role           string        `json:"role"`
	VehicleTypes   []string      `json:"vehicle_types"`
	EntryMethods   []string      `json:"entry_methods,omitempty"`
	ExitMethods    []string      `json:"exit_methods,omitempty"`
	PaymentMethods []string      `json:"payment_methods,omitempty"`
	ANPR           string        `json:"anpr"` // on/off, tahap pertama selalu off
	Tariff         tarif.Profile `json:"tariff_profile"`
	Display        Display       `json:"display"`
	Gate           GateTiming    `json:"gate"`
}

// Display berisi teks layar.
type Display struct {
	Language     string `json:"language"`
	Welcome      string `json:"welcome"`
	SiteName     string `json:"site_name"`
	TicketFooter string `json:"ticket_footer"`
}

// GateTiming mengatur palang.
type GateTiming struct {
	// Palang menutup sendiri jika kendaraan tidak lewat dalam waktu ini.
	AutoCloseSeconds int `json:"auto_close_seconds"`
}

// Validate memeriksa config. Pesan error ditujukan untuk admin.
func (d Door) Validate() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	if d.Version <= 0 {
		add("versi config harus lebih dari 0")
	}
	if d.Site == "" || d.Device == "" {
		add("site dan device wajib diisi")
	}
	if strings.ContainsAny(d.Site+d.Device, "/+# ") {
		add("site dan device tidak boleh berisi spasi, /, + atau #")
	}
	switch d.Role {
	case RoleEntry, RoleExit:
	default:
		add("role harus entry atau exit, bukan %q", d.Role)
	}
	if len(d.VehicleTypes) == 0 {
		add("pilih minimal satu jenis kendaraan")
	}
	for _, v := range d.VehicleTypes {
		if v != tarif.Car && v != tarif.Motorcycle {
			add("jenis kendaraan %q tidak dikenal", v)
		}
	}
	checkMethods := func(name string, list []string) {
		for _, m := range list {
			if !knownMethods[m] {
				add("%s: metode %q tidak dikenal", name, m)
			} else if !availableMethods[m] {
				add("%s: metode %q belum tersedia di versi ini", name, m)
			}
		}
	}
	if d.Role == RoleEntry {
		if len(d.EntryMethods) == 0 {
			add("pintu masuk butuh minimal satu metode masuk")
		}
		checkMethods("entry_methods", d.EntryMethods)
	}
	if d.Role == RoleExit {
		if len(d.ExitMethods) == 0 {
			add("pintu keluar butuh minimal satu metode keluar")
		}
		checkMethods("exit_methods", d.ExitMethods)
		if len(d.PaymentMethods) == 0 {
			add("pintu keluar butuh minimal satu metode bayar")
		}
		for _, p := range d.PaymentMethods {
			if !knownPayments[p] {
				add("metode bayar %q tidak dikenal", p)
			} else if !availablePayments[p] {
				add("metode bayar %q belum tersedia di versi ini", p)
			}
		}
	}
	if d.ANPR != "" && d.ANPR != "off" {
		add("baca plat belum tersedia di versi ini, isi anpr dengan off")
	}
	if err := d.Tariff.Validate(); err != nil {
		add("profil tarif: %v", err)
	} else {
		for _, v := range d.VehicleTypes {
			if _, err := d.Tariff.Find(tarif.Public, v); err != nil {
				add("profil tarif belum punya aturan umum untuk %s", v)
			}
		}
	}
	if d.Gate.AutoCloseSeconds < 0 || d.Gate.AutoCloseSeconds > 600 {
		add("auto_close_seconds harus 0 sampai 600")
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Has memeriksa apakah daftar berisi nilai.
func Has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// AutoClose mengembalikan batas waktu palang (bawaan 30 detik).
func (d Door) AutoClose() int {
	if d.Gate.AutoCloseSeconds == 0 {
		return 30
	}
	return d.Gate.AutoCloseSeconds
}
