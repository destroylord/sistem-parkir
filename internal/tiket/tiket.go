// Package tiket membuat dan memeriksa isi QR tiket parkir.
//
// Isi QR: "PK1.<data>.<tanda tangan>", keduanya base64url tanpa padding.
// Tanda tangannya HMAC-SHA256 (dipotong 16 byte) dengan kunci per lokasi,
// sehingga pintu keluar bisa memeriksa tiket tanpa bertanya ke server.
package tiket

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const prefix = "PK1"

// Ticket adalah data yang tercetak di QR.
type Ticket struct {
	SessionID     string `json:"s"`
	EntryUnix     int64  `json:"t"`
	Gate          string `json:"g"`
	Vehicle       string `json:"v"`
	TariffID      string `json:"pi"`
	TariffVersion int    `json:"pv"`
	Plate         string `json:"p,omitempty"` // diisi setelah baca plat aktif
}

// EntryTime mengembalikan waktu masuk.
func (t Ticket) EntryTime() time.Time { return time.Unix(t.EntryUnix, 0) }

var (
	ErrFormat    = errors.New("isi QR bukan tiket parkir ini")
	ErrSignature = errors.New("tanda tangan tiket tidak cocok")
)

// Sign mengubah tiket menjadi teks QR bertanda tangan.
func Sign(t Ticket, key []byte) (string, error) {
	if len(key) < 16 {
		return "", errors.New("kunci tiket terlalu pendek (minimal 16 byte)")
	}
	data, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	body := prefix + "." + enc.EncodeToString(data)
	return body + "." + enc.EncodeToString(mac(body, key)), nil
}

// Verify memeriksa tanda tangan dan mengembalikan isi tiket.
func Verify(code string, key []byte) (Ticket, error) {
	code = strings.TrimSpace(code)
	parts := strings.Split(code, ".")
	if len(parts) != 3 || parts[0] != prefix {
		return Ticket{}, ErrFormat
	}
	enc := base64.RawURLEncoding
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		return Ticket{}, ErrFormat
	}
	body := parts[0] + "." + parts[1]
	if !hmac.Equal(sig, mac(body, key)) {
		return Ticket{}, ErrSignature
	}
	data, err := enc.DecodeString(parts[1])
	if err != nil {
		return Ticket{}, ErrFormat
	}
	var t Ticket
	if err := json.Unmarshal(data, &t); err != nil {
		return Ticket{}, ErrFormat
	}
	if t.SessionID == "" || t.EntryUnix == 0 {
		return Ticket{}, fmt.Errorf("%w: data tiket tidak lengkap", ErrFormat)
	}
	return t, nil
}

func mac(body string, key []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(body))
	return h.Sum(nil)[:16]
}

var b32 = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

// NewSessionID membuat ID sesi acak yang pendek dan mudah dibaca operator.
// Diawali waktu (detik) supaya bisa diurutkan, lalu 5 byte acak.
func NewSessionID(now time.Time) string {
	var b [9]byte
	u := uint32(now.Unix())
	b[0], b[1], b[2], b[3] = byte(u>>24), byte(u>>16), byte(u>>8), byte(u)
	if _, err := rand.Read(b[4:]); err != nil {
		panic(err)
	}
	return b32.EncodeToString(b[:])
}
