package perangkat

import (
	"bufio"
	"context"
	"log/slog"
	"os"
	"strings"
	"time"
)

// ReadScanner membaca hasil pindai baris demi baris dari berkas perangkat,
// misalnya /dev/ttyACM0. Atur pemindai QR ke mode "USB serial / USB COM"
// dengan akhiran Enter. Jika berkas tertutup (kabel dicabut), dicoba buka lagi.
//
// Belum diuji dengan pemindai asli.
func ReadScanner(ctx context.Context, device string, fn func(code string)) {
	for ctx.Err() == nil {
		f, err := os.Open(device)
		if err != nil {
			slog.Warn("pemindai belum bisa dibuka, dicoba lagi", "perangkat", device, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}
		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				f.Close()
			case <-done:
			}
		}()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			code := strings.TrimSpace(sc.Text())
			if code != "" {
				fn(code)
			}
		}
		close(done)
		f.Close()
		if ctx.Err() == nil {
			slog.Warn("pemindai terputus, dicoba buka lagi", "perangkat", device)
			time.Sleep(time.Second)
		}
	}
}
