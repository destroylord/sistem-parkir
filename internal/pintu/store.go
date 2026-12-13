package pintu

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"parkir/internal/konfig"
	"parkir/internal/tarif"
)

// Store adalah database lokal pintu (SQLite). Semua transaksi ditulis di
// sini lebih dulu, bersama pesan untuk server di tabel outbox, dalam satu
// transaksi database. Jadi tidak ada transaksi yang hilang saat internet
// putus atau listrik padam.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS kv (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tariffs (
	id      TEXT NOT NULL,
	version INTEGER NOT NULL,
	body    TEXT NOT NULL,
	PRIMARY KEY (id, version)
);
CREATE TABLE IF NOT EXISTS sessions (
	id             TEXT PRIMARY KEY,
	entry_at       INTEGER NOT NULL,
	vehicle        TEXT NOT NULL,
	tariff_id      TEXT NOT NULL,
	tariff_version INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS used_tickets (
	session_id TEXT PRIMARY KEY,
	exit_at    INTEGER NOT NULL,
	amount     INTEGER NOT NULL,
	payment    TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS outbox (
	seq        INTEGER PRIMARY KEY AUTOINCREMENT,
	topic      TEXT NOT NULL,
	payload    BLOB NOT NULL,
	created_at INTEGER NOT NULL
);
`

// OpenStore membuka (atau membuat) database di path.
func OpenStore(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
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

// --- config ---

// LoadConfig mengembalikan config yang terakhir dipakai (nil jika belum ada).
func (s *Store) LoadConfig() (*konfig.Door, error) {
	var body string
	err := s.db.QueryRow(`SELECT value FROM kv WHERE key='config'`).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c konfig.Door
	if err := json.Unmarshal([]byte(body), &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// SaveConfig menyimpan config baru, config lama disimpan sebagai cadangan,
// dan profil tarifnya disimpan permanen (dipakai untuk tiket lama).
func (s *Store) SaveConfig(c konfig.Door) error {
	body, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tb, err := json.Marshal(c.Tariff)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO kv(key,value) SELECT 'config_prev', value FROM kv WHERE key='config'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO kv(key,value) VALUES('config',?)`, string(body)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO tariffs(id,version,body) VALUES(?,?,?)`, c.Tariff.ID, c.Tariff.Version, string(tb)); err != nil {
		return err
	}
	return tx.Commit()
}

// Tariff mengambil profil tarif versi tertentu.
func (s *Store) Tariff(id string, version int) (*tarif.Profile, error) {
	var body string
	err := s.db.QueryRow(`SELECT body FROM tariffs WHERE id=? AND version=?`, id, version).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p tarif.Profile
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// --- transaksi ---

type outMsg struct {
	topic   string
	payload []byte
}

// SaveEntry menyimpan sesi masuk dan pesannya untuk server.
func (s *Store) SaveEntry(id string, entryAt time.Time, vehicle, tariffID string, tariffVersion int, msg outMsg) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO sessions(id,entry_at,vehicle,tariff_id,tariff_version) VALUES(?,?,?,?,?)`,
		id, entryAt.Unix(), vehicle, tariffID, tariffVersion); err != nil {
		return err
	}
	if err := enqueue(tx, msg, entryAt); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrAlreadyUsed: tiket sudah dipakai keluar di pintu ini.
var ErrAlreadyUsed = errors.New("tiket sudah dipakai keluar")

// UsedAt mengembalikan waktu tiket dipakai keluar di pintu ini (zero jika belum).
func (s *Store) UsedAt(sessionID string) (time.Time, error) {
	var at int64
	err := s.db.QueryRow(`SELECT exit_at FROM used_tickets WHERE session_id=?`, sessionID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(at, 0), nil
}

// SaveExit menandai tiket sudah dipakai dan menyimpan pesannya untuk server.
// Tiket yang sudah dipakai mengembalikan ErrAlreadyUsed.
func (s *Store) SaveExit(sessionID string, exitAt time.Time, amount int64, payment string, msg outMsg) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR IGNORE INTO used_tickets(session_id,exit_at,amount,payment) VALUES(?,?,?,?)`,
		sessionID, exitAt.Unix(), amount, payment)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAlreadyUsed
	}
	if err := enqueue(tx, msg, exitAt); err != nil {
		return err
	}
	return tx.Commit()
}

// Enqueue menyimpan pesan lain untuk server (misalnya error perangkat).
func (s *Store) Enqueue(topic string, payload []byte, at time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := enqueue(tx, outMsg{topic, payload}, at); err != nil {
		return err
	}
	return tx.Commit()
}

func enqueue(tx *sql.Tx, m outMsg, at time.Time) error {
	_, err := tx.Exec(`INSERT INTO outbox(topic,payload,created_at) VALUES(?,?,?)`, m.topic, m.payload, at.Unix())
	return err
}

// --- outbox ---

type queued struct {
	seq     int64
	topic   string
	payload []byte
}

// Peek mengambil pesan tertua yang belum terkirim.
func (s *Store) Peek(limit int) ([]queued, error) {
	rows, err := s.db.Query(`SELECT seq,topic,payload FROM outbox ORDER BY seq LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queued
	for rows.Next() {
		var q queued
		if err := rows.Scan(&q.seq, &q.topic, &q.payload); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// Ack menghapus pesan yang sudah dikonfirmasi broker.
func (s *Store) Ack(seq int64) error {
	_, err := s.db.Exec(`DELETE FROM outbox WHERE seq=?`, seq)
	return err
}

// QueueLength menghitung pesan yang belum terkirim.
func (s *Store) QueueLength() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM outbox`).Scan(&n)
	return n
}
