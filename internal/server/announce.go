package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/eclipse/paho.golang/paho"

	"parkir/internal/pesan"
)

// StatusWill adalah pesan yang dikirim broker jika server putus tiba-tiba.
func StatusWill() *paho.WillMessage {
	b, _ := json.Marshal(pesan.Status{Online: false})
	return &paho.WillMessage{Topic: pesan.ServerStatus, Payload: b, QoS: 1, Retain: true}
}

// Announce memberi tahu semua pintu bahwa server online atau offline.
// Panggil Announce(true) setelah berlangganan, dan Announce(false) sebelum
// server berhenti dengan rapi.
func (s *Server) Announce(ctx context.Context, online bool) {
	if s.Pub == nil {
		return
	}
	b, _ := json.Marshal(pesan.Status{Online: online, At: s.now()})
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_ = s.Pub.Publish(cctx, pesan.ServerStatus, b, true, nil)
}
