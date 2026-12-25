package storage

import (
	"database/sql"

	_ "github.com/mattn/go-sqlite3"
)

type Store struct{ db *sql.DB }

func (s *Store) Close() error { return s.db.Close() }

func Open() (*Store, error) {
	db, err := sql.Open("sqlite3", "data/bot.sqlite")
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(1)

	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, total INTEGER DEFAULT 0, preview INTEGER DEFAULT 1, lang TEXT DEFAULT 'en')"); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

type User struct {
	Total    int
	Preview  bool
	Language string
}

func (s *Store) RecordUpload(id int64) error {
	_, err := s.db.Exec("UPDATE users SET total=total+1 WHERE id=?", id)
	return err
}

func (s *Store) Preferences(id int64, action string) (User, error) {
	var u User
	if _, err := s.db.Exec("INSERT OR IGNORE INTO users(id) VALUES(?)", id); err != nil {
		return u, err
	}
	switch action {
	case "en", "zh":
		if _, err := s.db.Exec("UPDATE users SET lang=? WHERE id=?", action, id); err != nil {
			return u, err
		}
	case "on", "off":
		if _, err := s.db.Exec("UPDATE users SET preview=? WHERE id=?", action == "on", id); err != nil {
			return u, err
		}
	}
	err := s.db.QueryRow("SELECT total,preview,lang FROM users WHERE id=?", id).Scan(&u.Total, &u.Preview, &u.Language)
	return u, err
}
