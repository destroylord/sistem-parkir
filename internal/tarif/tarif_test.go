package tarif

import (
	"testing"
	"time"
)

// Angka di sini hanya contoh untuk tes. Angka sebenarnya diatur dari dashboard.
func sampleProfile() Profile {
	return Profile{
		ID: "mall-contoh", Version: 1, Name: "Contoh mall",
		Rules: []Rule{
			{UserType: Public, VehicleType: Car, Kind: KindHourly,
				GraceMinutes: 15, FirstHour: 5000, NextHour: 4000,
				DailyMax: 50000, LostTicketFee: 75000},
			{UserType: Public, VehicleType: Motorcycle, Kind: KindProgressive,
				GraceMinutes: 10, DailyMax: 20000, LostTicketFee: 30000,
				Blocks: []Block{{Hours: 1, PerHour: 3000}, {Hours: 2, PerHour: 2000}, {Hours: 0, PerHour: 1000}}},
		},
	}
}

var t0 = time.Date(2026, 12, 12, 9, 0, 0, 0, time.FixedZone("WIB", 7*3600))

func at(d time.Duration) time.Time { return t0.Add(d) }

func TestCalculate(t *testing.T) {
	p := sampleProfile()
	min := time.Minute
	hr := time.Hour
	cases := []struct {
		name    string
		vehicle string
		dur     time.Duration
		want    int64
	}{
		// Mobil, per jam
		{"mobil masa gratis", Car, 15 * min, 0},
		{"mobil lewat masa gratis", Car, 16 * min, 5000},
		{"mobil pas 1 jam", Car, 1 * hr, 5000},
		{"mobil lewat 1 menit", Car, 1*hr + 1*min, 9000},
		{"mobil pas 3 jam", Car, 3 * hr, 13000},
		{"mobil 3 jam 1 menit", Car, 3*hr + 1*min, 17000},
		{"mobil kena maksimum harian", Car, 23 * hr, 50000},
		{"mobil pas 24 jam", Car, 24 * hr, 50000},
		{"mobil menginap 24 jam 30 menit", Car, 24*hr + 30*min, 55000},
		{"mobil menginap 2 hari 5 jam", Car, 53 * hr, 100000 + 21000},
		// Motor, progresif: jam 1 = 3000, jam 2-3 = 2000, jam 4 ke atas = 1000
		{"motor masa gratis", Motorcycle, 10 * min, 0},
		{"motor lewat masa gratis", Motorcycle, 11 * min, 3000},
		{"motor pas 1 jam", Motorcycle, 1 * hr, 3000},
		{"motor lewat 1 menit", Motorcycle, 1*hr + 1*min, 5000},
		{"motor 3 jam", Motorcycle, 3 * hr, 7000},
		{"motor 5 jam", Motorcycle, 5 * hr, 9000},
		{"motor kena maksimum harian", Motorcycle, 22 * hr, 20000},
		{"motor menginap 25 jam", Motorcycle, 25 * hr, 23000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := p.Calculate(Public, c.vehicle, t0, at(c.dur))
			if err != nil {
				t.Fatal(err)
			}
			if got.Amount != c.want {
				t.Fatalf("dapat %d, harusnya %d (%+v)", got.Amount, c.want, got)
			}
		})
	}
}

func TestFlat(t *testing.T) {
	r := Rule{UserType: Public, VehicleType: Car, Kind: KindFlat, FlatAmount: 10000, GraceMinutes: 5}
	cases := map[time.Duration]int64{
		5 * time.Minute:               0,
		6 * time.Minute:               10000,
		23 * time.Hour:                10000,
		24 * time.Hour:                10000,
		24*time.Hour + 1*time.Minute:  20000, // menginap: dihitung ulang setiap 24 jam
		48*time.Hour + 30*time.Minute: 30000,
	}
	for d, want := range cases {
		got, err := r.Calculate(t0, at(d))
		if err != nil || got.Amount != want {
			t.Errorf("%v: dapat %d (%v), harusnya %d", d, got.Amount, err, want)
		}
	}
}

func TestFree(t *testing.T) {
	r := Rule{UserType: Public, VehicleType: Motorcycle, Kind: KindFree, FreeMinutes: 120, NextHour: 2000, DailyMax: 10000}
	cases := map[time.Duration]int64{
		0:                           0,
		2 * time.Hour:               0,
		2*time.Hour + 1*time.Minute: 2000,
		3 * time.Hour:               2000,
		3*time.Hour + 1*time.Minute: 4000,
		20 * time.Hour:              10000, // maksimum harian
		30 * time.Hour:              20000, // dua periode 24 jam
		0 - 30*time.Second + 0:      0,     // selisih jam kecil dianggap 0
	}
	for d, want := range cases {
		got, err := r.Calculate(t0, at(d))
		if err != nil || got.Amount != want {
			t.Errorf("%v: dapat %d (%v), harusnya %d", d, got.Amount, err, want)
		}
	}
	always := Rule{UserType: Public, VehicleType: Car, Kind: KindFree}
	if got, _ := always.Calculate(t0, at(72*time.Hour)); got.Amount != 0 {
		t.Errorf("gratis tanpa batas harus 0, dapat %d", got.Amount)
	}
}

func TestTolerance(t *testing.T) {
	r := Rule{UserType: Public, VehicleType: Car, Kind: KindHourly, FirstHour: 5000, NextHour: 4000, ToleranceMinutes: 5}
	cases := map[time.Duration]int64{
		30 * time.Minute:             5000,
		1*time.Hour + 5*time.Minute:  5000, // masih dalam toleransi
		1*time.Hour + 6*time.Minute:  9000,
		24*time.Hour + 3*time.Minute: 5000 + 23*4000, // sisa 3 menit tidak ditagih
	}
	for d, want := range cases {
		got, err := r.Calculate(t0, at(d))
		if err != nil || got.Amount != want {
			t.Errorf("%v: dapat %d (%v), harusnya %d", d, got.Amount, err, want)
		}
	}
}

func TestLostTicket(t *testing.T) {
	p := sampleProfile()
	for v, want := range map[string]int64{Car: 75000, Motorcycle: 30000} {
		got, err := p.LostTicket(Public, v)
		if err != nil || got.Amount != want {
			t.Errorf("%s: dapat %d (%v), harusnya %d", v, got.Amount, err, want)
		}
	}
}

func TestErrors(t *testing.T) {
	p := sampleProfile()
	if _, err := p.Calculate(Member, Car, t0, at(time.Hour)); err == nil {
		t.Error("aturan member belum ada, harus error")
	}
	if _, err := p.Calculate(Public, Car, t0, at(-2*time.Minute)); err == nil {
		t.Error("keluar sebelum masuk harus error")
	}
}

func TestValidate(t *testing.T) {
	if err := sampleProfile().Validate(); err != nil {
		t.Fatalf("profil contoh harus sah: %v", err)
	}
	bad := []Profile{
		{ID: "", Version: 1, Rules: sampleProfile().Rules},
		{ID: "x", Version: 0, Rules: sampleProfile().Rules},
		{ID: "x", Version: 1},
		{ID: "x", Version: 1, Rules: []Rule{{UserType: Public, VehicleType: Car, Kind: "aneh"}}},
		{ID: "x", Version: 1, Rules: []Rule{{UserType: Public, VehicleType: Car, Kind: KindProgressive}}},
		{ID: "x", Version: 1, Rules: []Rule{{UserType: Public, VehicleType: Car, Kind: KindHourly, FirstHour: -1}}},
		{ID: "x", Version: 1, Rules: []Rule{
			{UserType: Public, VehicleType: Car, Kind: KindFlat},
			{UserType: Public, VehicleType: Car, Kind: KindFlat}}},
	}
	for i, p := range bad {
		if err := p.Validate(); err == nil {
			t.Errorf("profil salah ke-%d lolos validasi", i)
		}
	}
}
