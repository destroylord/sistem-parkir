package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"parkir/internal/konfig"
	"parkir/internal/pesan"
	"parkir/internal/tarif"
)

// Store adalah database server.
//
// Tahap pertama memakai SQLite supaya bisa dicoba tanpa memasang apa pun.
// Pindah ke PostgreSQL (sesuai desain) direncanakan saat dashboard dibuat;
// semua akses database ada di file ini, jadi yang diganti hanya file ini.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS tariffs (
	id         TEXT NOT NULL,
	version    INTEGER NOT NULL,
	body       TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (id, version)
);
CREATE TABLE IF NOT EXISTS devices (
	site           TEXT NOT NULL,
	device         TEXT NOT NULL,
	config_version INTEGER NOT NULL DEFAULT 0,
	config_body    TEXT NOT NULL DEFAULT '',
	ack_version    INTEGER NOT NULL DEFAULT 0,
	ack_status     TEXT NOT NULL DEFAULT '',
	ack_message    TEXT NOT NULL DEFAULT '',
	online         INTEGER NOT NULL DEFAULT 0,
	last_seen      INTEGER NOT NULL DEFAULT 0,
	heartbeat      TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (site, device)
);
CREATE TABLE IF NOT EXISTS sessions (
	id             TEXT PRIMARY KEY,
	site           TEXT NOT NULL,
	entry_gate     TEXT NOT NULL DEFAULT '',
	vehicle        TEXT NOT NULL DEFAULT '',
	tariff_id      TEXT NOT NULL DEFAULT '',
	tariff_version INTEGER NOT NULL DEFAULT 0,
	entry_at       INTEGER NOT NULL DEFAULT 0,
	status         TEXT NOT NULL DEFAULT 'open',
	exit_gate      TEXT NOT NULL DEFAULT '',
	exit_at        INTEGER NOT NULL DEFAULT 0,
	amount         INTEGER NOT NULL DEFAULT 0,
	payment        TEXT NOT NULL DEFAULT '',
	lost_ticket    INTEGER NOT NULL DEFAULT 0,
	calc_offline   INTEGER NOT NULL DEFAULT 0,
	exit_offline   INTEGER NOT NULL DEFAULT 0,
	flag           TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS sessions_status ON sessions(site, status);
CREATE INDEX IF NOT EXISTS sessions_exit ON sessions(site, exit_at);
CREATE TABLE IF NOT EXISTS events (
	id          TEXT PRIMARY KEY,
	site        TEXT NOT NULL,
	device      TEXT NOT NULL,
	type        TEXT NOT NULL,
	at          INTEGER NOT NULL,
	offline     INTEGER NOT NULL,
	received_at INTEGER NOT NULL,
	body        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_at ON events(site, at);
`

// OpenStore membuka database server.
func OpenStore(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("membuat tabel: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// --- tarif ---

// SaveTariff menyimpan profil tarif sebagai versi baru dan mengembalikan
// profil dengan nomor versinya.
func (s *Store) SaveTariff(p tarif.Profile, now time.Time) (tarif.Profile, error) {
	var last int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM tariffs WHERE id=?`, p.ID).Scan(&last)
	p.Version = last + 1
	if err := p.Validate(); err != nil {
		return p, err
	}
	b, _ := json.Marshal(p)
	_, err := s.db.Exec(`INSERT INTO tariffs(id,version,body,created_at) VALUES(?,?,?,?)`, p.ID, p.Version, string(b), now.Unix())
	return p, err
}

// Tariff mengambil satu versi profil (version 0 = versi terbaru).
func (s *Store) Tariff(id string, version int) (*tarif.Profile, error) {
	q := `SELECT body FROM tariffs WHERE id=? AND version=?`
	args := []any{id, version}
	if version == 0 {
		q = `SELECT body FROM tariffs WHERE id=? ORDER BY version DESC LIMIT 1`
		args = []any{id}
	}
	var body string
	err := s.db.QueryRow(q, args...).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p tarif.Profile
	return &p, json.Unmarshal([]byte(body), &p)
}

// LatestTariffs mengembalikan versi terbaru setiap profil.
func (s *Store) LatestTariffs() ([]tarif.Profile, error) {
	rows, err := s.db.Query(`SELECT body FROM tariffs t WHERE version=(SELECT MAX(version) FROM tariffs WHERE id=t.id) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []tarif.Profile
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var p tarif.Profile
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- perangkat ---

// Device adalah ringkasan satu pintu untuk dashboard.
type Device struct {
	Site       string           `json:"site"`
	Device     string           `json:"device"`
	Config     *konfig.Door     `json:"config,omitempty"`
	AckVersion int              `json:"ack_version"`
	AckStatus  string           `json:"ack_status"`
	AckMessage string           `json:"ack_message,omitempty"`
	Online     bool             `json:"online"`
	LastSeen   time.Time        `json:"last_seen"`
	Heartbeat  *pesan.Heartbeat `json:"heartbeat,omitempty"`
}

// NextConfigVersion mengembalikan nomor versi config berikutnya untuk pintu.
func (s *Store) NextConfigVersion(site, device string) int {
	var v int
	_ = s.db.QueryRow(`SELECT config_version FROM devices WHERE site=? AND device=?`, site, device).Scan(&v)
	return v + 1
}

// SaveConfig menyimpan config pintu.
func (s *Store) SaveConfig(c konfig.Door) error {
	b, _ := json.Marshal(c)
	_, err := s.db.Exec(`INSERT INTO devices(site,device,config_version,config_body) VALUES(?,?,?,?)
		ON CONFLICT(site,device) DO UPDATE SET config_version=excluded.config_version, config_body=excluded.config_body`,
		c.Site, c.Device, c.Version, string(b))
	return err
}

// Devices mengembalikan semua pintu.
func (s *Store) Devices() ([]Device, error) {
	rows, err := s.db.Query(`SELECT site,device,config_body,ack_version,ack_status,ack_message,online,last_seen,heartbeat FROM devices ORDER BY site,device`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		var body, hb string
		var online int
		var seen int64
		if err := rows.Scan(&d.Site, &d.Device, &body, &d.AckVersion, &d.AckStatus, &d.AckMessage, &online, &seen, &hb); err != nil {
			return nil, err
		}
		if body != "" {
			var c konfig.Door
			if json.Unmarshal([]byte(body), &c) == nil {
				d.Config = &c
			}
		}
		if hb != "" {
			var h pesan.Heartbeat
			if json.Unmarshal([]byte(hb), &h) == nil {
				d.Heartbeat = &h
			}
		}
		d.Online = online == 1
		if seen > 0 {
			d.LastSeen = time.Unix(seen, 0)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) touchDevice(site, device string, now time.Time) {
	_, _ = s.db.Exec(`INSERT INTO devices(site,device,last_seen) VALUES(?,?,?)
		ON CONFLICT(site,device) DO UPDATE SET last_seen=excluded.last_seen`, site, device, now.Unix())
}

// SetAck mencatat laporan config dari pintu.
func (s *Store) SetAck(site, device string, a pesan.ConfigAck, now time.Time) error {
	s.touchDevice(site, device, now)
	_, err := s.db.Exec(`UPDATE devices SET ack_version=?, ack_status=?, ack_message=? WHERE site=? AND device=?`,
		a.Version, a.Status, a.Message, site, device)
	return err
}

// SetStatus mencatat online/offline.
func (s *Store) SetStatus(site, device string, online bool, now time.Time) error {
	s.touchDevice(site, device, now)
	v := 0
	if online {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE devices SET online=? WHERE site=? AND device=?`, v, site, device)
	return err
}

// SetHeartbeat mencatat heartbeat terakhir.
func (s *Store) SetHeartbeat(site, device string, h pesan.Heartbeat, now time.Time) error {
	s.touchDevice(site, device, now)
	b, _ := json.Marshal(h)
	_, err := s.db.Exec(`UPDATE devices SET heartbeat=?, online=1 WHERE site=? AND device=?`, string(b), site, device)
	return err
}

// --- sesi dan event ---

// ErrDuplicate: event dengan ID ini sudah pernah diproses.
var ErrDuplicate = errors.New("event sudah pernah diproses")

// SaveEvent menyimpan event sekali saja, dan memperbarui sesi dalam satu
// transaksi database. Event yang sama dikirim dua kali mengembalikan
// ErrDuplicate dan tidak mengubah apa pun.
func (s *Store) SaveEvent(ev pesan.Event, raw []byte, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR IGNORE INTO events(id,site,device,type,at,offline,received_at,body) VALUES(?,?,?,?,?,?,?,?)`,
		ev.ID, ev.Site, ev.Device, ev.Type, ev.At.Unix(), b2i(ev.Offline), now.Unix(), string(raw))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDuplicate
	}
	switch ev.Type {
	case pesan.EventEntry:
		e := ev.Entry
		if e == nil {
			return errors.New("event masuk tanpa data")
		}
		// Jika data keluar sudah lebih dulu sampai, hanya lengkapi data masuk.
		_, err = tx.Exec(`INSERT INTO sessions(id,site,entry_gate,vehicle,tariff_id,tariff_version,entry_at,status)
			VALUES(?,?,?,?,?,?,?,'open')
			ON CONFLICT(id) DO UPDATE SET entry_gate=excluded.entry_gate, vehicle=excluded.vehicle,
				tariff_id=excluded.tariff_id, tariff_version=excluded.tariff_version, entry_at=excluded.entry_at`,
			e.SessionID, ev.Site, ev.Device, e.Vehicle, e.TariffID, e.TariffVersion, e.EntryAt.Unix())
	case pesan.EventExit:
		x := ev.Exit
		if x == nil {
			return errors.New("event keluar tanpa data")
		}
		var status string
		err = tx.QueryRow(`SELECT status FROM sessions WHERE id=?`, x.SessionID).Scan(&status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// Data masuk belum sampai (pintu masuk masih offline) atau tiket hilang.
			_, err = tx.Exec(`INSERT INTO sessions(id,site,entry_gate,vehicle,tariff_id,tariff_version,entry_at,status,
				exit_gate,exit_at,amount,payment,lost_ticket,calc_offline,exit_offline)
				VALUES(?,?,?,?,?,?,?,'closed',?,?,?,?,?,?,?)`,
				x.SessionID, ev.Site, x.EntryGate, x.Vehicle, x.TariffID, x.TariffVersion, unixOrZero(x.EntryAt, x.LostTicket),
				ev.Device, x.ExitAt.Unix(), x.Amount, x.Payment, b2i(x.LostTicket), b2i(x.CalcOffline), b2i(ev.Offline))
		case err != nil:
			return err
		case status == "closed":
			// Tiket yang sama keluar dua kali (mungkin di dua pintu saat offline).
			_, err = tx.Exec(`UPDATE sessions SET flag=? WHERE id=?`,
				fmt.Sprintf("tiket dipakai keluar lagi di %s pukul %s, tarif %d", ev.Device, x.ExitAt.Format("15:04"), x.Amount), x.SessionID)
		default:
			_, err = tx.Exec(`UPDATE sessions SET status='closed', exit_gate=?, exit_at=?, amount=?, payment=?,
				lost_ticket=?, calc_offline=?, exit_offline=? WHERE id=?`,
				ev.Device, x.ExitAt.Unix(), x.Amount, x.Payment, b2i(x.LostTicket), b2i(x.CalcOffline), b2i(ev.Offline), x.SessionID)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func unixOrZero(t time.Time, lost bool) int64 {
	if lost {
		return 0
	}
	return t.Unix()
}

// Session adalah satu sesi parkir.
type Session struct {
	ID            string    `json:"id"`
	Site          string    `json:"site"`
	EntryGate     string    `json:"entry_gate"`
	Vehicle       string    `json:"vehicle"`
	TariffID      string    `json:"tariff_id"`
	TariffVersion int       `json:"tariff_version"`
	EntryAt       time.Time `json:"entry_at"`
	Status        string    `json:"status"`
	ExitGate      string    `json:"exit_gate,omitempty"`
	ExitAt        time.Time `json:"exit_at,omitempty"`
	Amount        int64     `json:"amount"`
	Payment       string    `json:"payment,omitempty"`
	LostTicket    bool      `json:"lost_ticket"`
	CalcOffline   bool      `json:"calc_offline"`
	ExitOffline   bool      `json:"exit_offline"`
	Flag          string    `json:"flag,omitempty"`
}

// GetSession mengambil satu sesi (nil jika tidak ada).
func (s *Store) GetSession(id string) (*Session, error) {
	rows, err := s.db.Query(sessionSelect+` WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	list, err := scanSessions(rows)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// Sessions mengembalikan sesi terbaru dengan status tertentu ("" = semua).
func (s *Store) Sessions(site, status string, limit int) ([]Session, error) {
	q := sessionSelect + ` WHERE (?='' OR site=?) AND (?='' OR status=?)`
	if status == "closed" {
		q += ` ORDER BY exit_at DESC`
	} else {
		q += ` ORDER BY entry_at DESC`
	}
	q += ` LIMIT ?`
	rows, err := s.db.Query(q, site, site, status, status, limit)
	if err != nil {
		return nil, err
	}
	return scanSessions(rows)
}

// Summary adalah ringkasan pendapatan dalam satu rentang waktu.
type Summary struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Entries   int       `json:"entries"`
	Exits     int       `json:"exits"`
	Cash      int64     `json:"cash"`
	CashCount int       `json:"cash_count"`
	FreeCount int       `json:"free_count"`
	LostCount int       `json:"lost_count"`
	OpenNow   int       `json:"open_now"`
	Flagged   int       `json:"flagged"`
}

// Summarize menghitung ringkasan untuk satu lokasi.
func (s *Store) Summarize(site string, from, to time.Time) (Summary, error) {
	sum := Summary{From: from, To: to}
	f, t := from.Unix(), to.Unix()
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE (?='' OR site=?) AND entry_at>=? AND entry_at<?`, site, site, f, t).Scan(&sum.Entries)
	if err != nil {
		return sum, err
	}
	err = s.db.QueryRow(`SELECT COUNT(*),
			COALESCE(SUM(CASE WHEN payment='cash' THEN amount END),0),
			COALESCE(SUM(CASE WHEN payment='cash' THEN 1 END),0),
			COALESCE(SUM(CASE WHEN payment='free' THEN 1 END),0),
			COALESCE(SUM(lost_ticket),0)
		FROM sessions WHERE (?='' OR site=?) AND status='closed' AND exit_at>=? AND exit_at<?`, site, site, f, t).
		Scan(&sum.Exits, &sum.Cash, &sum.CashCount, &sum.FreeCount, &sum.LostCount)
	if err != nil {
		return sum, err
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE (?='' OR site=?) AND status='open'`, site, site).Scan(&sum.OpenNow)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE (?='' OR site=?) AND flag!=''`, site, site).Scan(&sum.Flagged)
	return sum, nil
}

const sessionSelect = `SELECT id,site,entry_gate,vehicle,tariff_id,tariff_version,entry_at,status,exit_gate,exit_at,
	amount,payment,lost_ticket,calc_offline,exit_offline,flag FROM sessions`

func scanSessions(rows *sql.Rows) ([]Session, error) {
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var x Session
		var entry, exit int64
		var lost, calc, off int
		if err := rows.Scan(&x.ID, &x.Site, &x.EntryGate, &x.Vehicle, &x.TariffID, &x.TariffVersion, &entry, &x.Status,
			&x.ExitGate, &exit, &x.Amount, &x.Payment, &lost, &calc, &off, &x.Flag); err != nil {
			return nil, err
		}
		if entry > 0 {
			x.EntryAt = time.Unix(entry, 0)
		}
		if exit > 0 {
			x.ExitAt = time.Unix(exit, 0)
		}
		x.LostTicket, x.CalcOffline, x.ExitOffline = lost == 1, calc == 1, off == 1
		out = append(out, x)
	}
	return out, rows.Err()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
