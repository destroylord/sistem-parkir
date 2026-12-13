// Package tarif menghitung biaya parkir dari profil tarif yang diatur admin.
//
// Paket ini dipakai bersama oleh server dan agen pintu, sehingga hasil
// hitung di server dan di pintu (saat offline) selalu sama.
package tarif

import (
	"errors"
	"fmt"
	"time"
)

// Jenis kendaraan.
const (
	Car        = "car"
	Motorcycle = "motorcycle"
)

// Jenis pengguna. Di tahap pertama hanya "public" (pengunjung umum).
// "member" disiapkan untuk kartu RFID di tahap berikutnya.
const (
	Public = "public"
	Member = "member"
)

// Jenis aturan tarif.
const (
	KindFlat        = "flat"
	KindHourly      = "hourly"
	KindProgressive = "progressive"
	KindFree        = "free"
)

// Profile adalah satu profil tarif dari dashboard. Setiap perubahan
// menghasilkan Version baru. Kendaraan yang sudah di dalam tetap memakai
// versi saat ia masuk (versi itu ikut tercetak di tiket).
type Profile struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Name    string `json:"name"`
	Rules   []Rule `json:"rules"`
}

// Block adalah satu blok waktu pada tarif progresif.
// Hours = berapa jam blok ini berlaku (0 = semua jam sisanya).
type Block struct {
	Hours   int   `json:"hours"`
	PerHour int64 `json:"per_hour"`
}

// Rule adalah aturan tarif untuk satu jenis pengguna dan satu jenis kendaraan.
// Semua angka dalam rupiah dan menit.
type Rule struct {
	UserType    string `json:"user_type"`
	VehicleType string `json:"vehicle_type"`
	Kind        string `json:"kind"`

	// Masa gratis: jika lama parkir <= GraceMinutes, biaya 0.
	// Jika lewat, biaya dihitung dari menit pertama.
	GraceMinutes int `json:"grace_minutes"`
	// Pembulatan: menit lebih dari jam penuh yang <= ToleranceMinutes tidak
	// ditagih. Dengan 0, setiap jam yang sudah dimulai ditagih penuh.
	ToleranceMinutes int `json:"tolerance_minutes"`
	// Maksimum per 24 jam sejak masuk. 0 = tanpa batas.
	DailyMax int64 `json:"daily_max"`
	// Denda tiket hilang (dibayar sebagai pengganti tarif).
	LostTicketFee int64 `json:"lost_ticket_fee"`

	// flat: satu harga per masuk, dihitung ulang setiap 24 jam jika menginap.
	FlatAmount int64 `json:"flat_amount"`
	// hourly: jam pertama, lalu per jam berikutnya.
	FirstHour int64 `json:"first_hour"`
	NextHour  int64 `json:"next_hour"`
	// progressive: blok waktu berurutan.
	Blocks []Block `json:"blocks"`
	// free: gratis sampai FreeMinutes (0 = selalu gratis), lalu NextHour per
	// jam yang dimulai setelah batas itu.
	FreeMinutes int `json:"free_minutes"`
}

// Result adalah hasil hitung tarif.
type Result struct {
	Amount   int64         `json:"amount"`
	Duration time.Duration `json:"duration_ns"`
	Hours    int           `json:"hours"` // jam yang ditagih (informasi untuk layar)
	Days     int           `json:"days"`  // hari penuh (24 jam) jika menginap
	Note     string        `json:"note,omitempty"`
}

// Kesalahan yang bisa ditampilkan ke operator.
var (
	ErrNoRule       = errors.New("tidak ada aturan tarif untuk jenis kendaraan ini")
	ErrExitBeforeIn = errors.New("waktu keluar lebih awal dari waktu masuk, periksa jam perangkat")
)

// Find mencari aturan untuk jenis pengguna dan kendaraan.
func (p Profile) Find(userType, vehicle string) (Rule, error) {
	for _, r := range p.Rules {
		if r.UserType == userType && r.VehicleType == vehicle {
			return r, nil
		}
	}
	return Rule{}, fmt.Errorf("%w (%s, %s)", ErrNoRule, userType, vehicle)
}

// Calculate menghitung biaya untuk satu sesi.
func (p Profile) Calculate(userType, vehicle string, entry, exit time.Time) (Result, error) {
	r, err := p.Find(userType, vehicle)
	if err != nil {
		return Result{}, err
	}
	return r.Calculate(entry, exit)
}

// LostTicket menghitung biaya tiket hilang.
func (p Profile) LostTicket(userType, vehicle string) (Result, error) {
	r, err := p.Find(userType, vehicle)
	if err != nil {
		return Result{}, err
	}
	return Result{Amount: r.LostTicketFee, Note: "denda tiket hilang"}, nil
}

const day = 24 * time.Hour

// Calculate menghitung biaya dengan aturan ini.
func (r Rule) Calculate(entry, exit time.Time) (Result, error) {
	d := exit.Sub(entry)
	// Selisih jam kecil (kurang dari 1 menit) dianggap 0, misalnya jam dua
	// perangkat sedikit berbeda.
	if d < 0 {
		if d > -time.Minute {
			d = 0
		} else {
			return Result{}, ErrExitBeforeIn
		}
	}
	res := Result{Duration: d}

	if r.GraceMinutes > 0 && d <= time.Duration(r.GraceMinutes)*time.Minute {
		res.Note = "masa gratis"
		return res, nil
	}

	// Menginap: setiap 24 jam penuh dihitung sebagai satu hari,
	// sisanya dihitung seperti biasa, masing-masing dibatasi maksimum harian.
	days := int(d / day)
	rest := d - time.Duration(days)*day
	res.Days = days

	if r.Kind == KindFree {
		// Tarif gratis menghitung seluruh lama parkir sekaligus, karena
		// batas gratisnya dihitung dari waktu masuk.
		amt, hours := r.freeAmount(d)
		res.Days = 0
		res.Amount, res.Hours = amt, hours
		return res, nil
	}

	var total int64
	if days > 0 {
		full := r.dayAmount(day)
		total += int64(days) * full
	}
	// Sisa setelah hari penuh hanya ditagih jika melewati toleransi.
	if days == 0 || r.billedHours(rest) > 0 {
		amt, hours := r.periodAmount(rest)
		total += r.capDaily(amt)
		res.Hours = hours
	}
	res.Amount = total
	return res, nil
}

// dayAmount adalah biaya untuk satu hari penuh (24 jam).
func (r Rule) dayAmount(d time.Duration) int64 {
	amt, _ := r.periodAmount(d)
	return r.capDaily(amt)
}

func (r Rule) capDaily(amt int64) int64 {
	if r.DailyMax > 0 && amt > r.DailyMax {
		return r.DailyMax
	}
	return amt
}

// billedHours menghitung jam yang ditagih setelah pembulatan.
func (r Rule) billedHours(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	full := int(d / time.Hour)
	extra := d - time.Duration(full)*time.Hour
	if extra > time.Duration(r.ToleranceMinutes)*time.Minute {
		full++
	}
	return full
}

// periodAmount menghitung biaya untuk satu periode (paling lama 24 jam)
// sebelum dibatasi maksimum harian.
func (r Rule) periodAmount(d time.Duration) (int64, int) {
	switch r.Kind {
	case KindFlat:
		return r.FlatAmount, 0
	case KindHourly:
		h := r.billedHours(d)
		if h == 0 {
			// Kendaraan yang keluar dalam toleransi jam pertama tetap
			// membayar jam pertama (masa gratis diatur lewat GraceMinutes).
			h = 1
		}
		return r.FirstHour + int64(h-1)*r.NextHour, h
	case KindProgressive:
		h := r.billedHours(d)
		if h == 0 {
			h = 1
		}
		return progressive(r.Blocks, h), h
	}
	return 0, 0
}

func progressive(blocks []Block, hours int) int64 {
	var total int64
	left := hours
	for i, b := range blocks {
		if left <= 0 {
			break
		}
		n := b.Hours
		if n <= 0 || i == len(blocks)-1 && n < left {
			// blok terakhir berlaku untuk semua jam sisanya
			n = left
		}
		if n > left {
			n = left
		}
		total += int64(n) * b.PerHour
		left -= n
	}
	return total
}

func (r Rule) freeAmount(d time.Duration) (int64, int) {
	if r.FreeMinutes <= 0 {
		return 0, 0
	}
	limit := time.Duration(r.FreeMinutes) * time.Minute
	if d <= limit {
		return 0, 0
	}
	over := d - limit
	h := r.billedHours(over)
	if h == 0 {
		return 0, 0
	}
	amt := int64(h) * r.NextHour
	// Maksimum harian tetap berlaku per 24 jam.
	if r.DailyMax > 0 {
		days := int(d / day)
		limitTotal := int64(days+1) * r.DailyMax
		if amt > limitTotal {
			amt = limitTotal
		}
	}
	return amt, h
}

// Validate memeriksa profil sebelum dipakai.
func (p Profile) Validate() error {
	if p.ID == "" {
		return errors.New("profil tarif belum punya id")
	}
	if p.Version <= 0 {
		return errors.New("versi profil tarif harus lebih dari 0")
	}
	if len(p.Rules) == 0 {
		return errors.New("profil tarif belum punya aturan")
	}
	seen := map[string]bool{}
	for i, r := range p.Rules {
		key := r.UserType + "/" + r.VehicleType
		if seen[key] {
			return fmt.Errorf("aturan ke-%d: %s untuk %s muncul dua kali", i+1, r.UserType, r.VehicleType)
		}
		seen[key] = true
		if err := r.validate(); err != nil {
			return fmt.Errorf("aturan ke-%d (%s, %s): %w", i+1, r.UserType, r.VehicleType, err)
		}
	}
	return nil
}

func (r Rule) validate() error {
	if r.UserType != Public && r.UserType != Member {
		return fmt.Errorf("jenis pengguna %q tidak dikenal", r.UserType)
	}
	if r.VehicleType != Car && r.VehicleType != Motorcycle {
		return fmt.Errorf("jenis kendaraan %q tidak dikenal", r.VehicleType)
	}
	neg := r.GraceMinutes < 0 || r.ToleranceMinutes < 0 || r.DailyMax < 0 ||
		r.LostTicketFee < 0 || r.FlatAmount < 0 || r.FirstHour < 0 ||
		r.NextHour < 0 || r.FreeMinutes < 0
	if neg {
		return errors.New("angka tidak boleh negatif")
	}
	if r.ToleranceMinutes >= 60 {
		return errors.New("toleransi harus kurang dari 60 menit")
	}
	switch r.Kind {
	case KindFlat, KindHourly, KindFree:
	case KindProgressive:
		if len(r.Blocks) == 0 {
			return errors.New("tarif progresif butuh minimal satu blok")
		}
		for i, b := range r.Blocks {
			if b.PerHour < 0 || b.Hours < 0 {
				return errors.New("angka blok tidak boleh negatif")
			}
			if b.Hours == 0 && i != len(r.Blocks)-1 {
				return errors.New("blok dengan jam 0 (sisanya) harus di urutan terakhir")
			}
		}
	default:
		return fmt.Errorf("jenis aturan %q tidak dikenal", r.Kind)
	}
	return nil
}
