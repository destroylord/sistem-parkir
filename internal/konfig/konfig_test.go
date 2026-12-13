package konfig

import (
	"strings"
	"testing"

	"parkir/internal/tarif"
)

func exitDoor() Door {
	return Door{Version: 1, Site: "mall-uji", Device: "keluar-1", Role: RoleExit,
		VehicleTypes: []string{tarif.Car}, ExitMethods: []string{MethodQRTicket},
		PaymentMethods: []string{PayCash}, ANPR: "off",
		Tariff: tarif.Profile{ID: "umum", Version: 1, Rules: []tarif.Rule{
			{UserType: tarif.Public, VehicleType: tarif.Car, Kind: tarif.KindFlat, FlatAmount: 5000}}}}
}

func TestValidExitDoor(t *testing.T) {
	if err := exitDoor().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLaterPhaseFeaturesRejected(t *testing.T) {
	cases := map[string]func(*Door){
		"metode bayar \"qris\" belum tersedia": func(d *Door) { d.PaymentMethods = []string{PayCash, PayQRIS} },
		"\"rfid_member\" belum tersedia":       func(d *Door) { d.ExitMethods = []string{MethodRFIDMember} },
		"baca plat belum tersedia":             func(d *Door) { d.ANPR = "on" },
		"belum punya aturan umum untuk motorcycle": func(d *Door) {
			d.VehicleTypes = []string{tarif.Car, tarif.Motorcycle}
		},
		"butuh minimal satu metode bayar": func(d *Door) { d.PaymentMethods = nil },
		"tidak boleh berisi spasi":        func(d *Door) { d.Device = "keluar 1" },
	}
	for want, change := range cases {
		d := exitDoor()
		change(&d)
		err := d.Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: dapat %v", want, err)
		}
	}
}
