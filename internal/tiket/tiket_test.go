package tiket

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

var key = []byte("kunci-uji-0123456789abcdef")

func sample() Ticket {
	return Ticket{SessionID: NewSessionID(time.Now()), EntryUnix: 1765500000, Gate: "masuk-1",
		Vehicle: "car", TariffID: "mall", TariffVersion: 3}
}

func TestSignVerify(t *testing.T) {
	tk := sample()
	code, err := Sign(tk, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) > 200 {
		t.Errorf("isi QR terlalu panjang untuk printer 58mm: %d karakter", len(code))
	}
	got, err := Verify(code, key)
	if err != nil {
		t.Fatal(err)
	}
	if got != tk {
		t.Fatalf("isi berubah: %+v vs %+v", got, tk)
	}
}

func TestTamperedRejected(t *testing.T) {
	code, _ := Sign(sample(), key)
	parts := strings.Split(code, ".")
	// Ubah waktu masuk supaya tarif lebih murah.
	data, _ := base64.RawURLEncoding.DecodeString(parts[1])
	changed := strings.Replace(string(data), "1765500000", "1765590000", 1)
	parts[1] = base64.RawURLEncoding.EncodeToString([]byte(changed))
	if _, err := Verify(strings.Join(parts, "."), key); !errors.Is(err, ErrSignature) {
		t.Fatalf("tiket yang diubah harus ditolak, dapat %v", err)
	}
	if _, err := Verify(code, []byte("kunci-lain-0123456789abcdef")); !errors.Is(err, ErrSignature) {
		t.Fatalf("tiket dari lokasi lain harus ditolak, dapat %v", err)
	}
	for _, junk := range []string{"", "halo", "PK1.a.b", "https://contoh.id", "PK2." + parts[1] + "." + parts[2]} {
		if _, err := Verify(junk, key); err == nil {
			t.Errorf("%q harus ditolak", junk)
		}
	}
}

func TestShortKey(t *testing.T) {
	if _, err := Sign(sample(), []byte("pendek")); err == nil {
		t.Fatal("kunci pendek harus ditolak")
	}
}

func TestSessionIDUnique(t *testing.T) {
	seen := map[string]bool{}
	now := time.Now()
	for i := 0; i < 10000; i++ {
		id := NewSessionID(now)
		if seen[id] {
			t.Fatal("ID sesi kembar")
		}
		seen[id] = true
	}
}
