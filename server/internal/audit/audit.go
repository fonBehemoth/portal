// Package audit is the action and refusal journal (who, what, result, from where).
package audit

import (
	"database/sql"
	"time"
)

type Journal interface {
	Log(actor int64, action, target, result, ip string)
}

type SQLJournal struct{ db *sql.DB }

func New(db *sql.DB) (*SQLJournal, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS audit_log(
		id INTEGER PRIMARY KEY, at INTEGER NOT NULL, actor INTEGER, action TEXT NOT NULL,
		target TEXT, result TEXT NOT NULL, ip TEXT)`)
	return &SQLJournal{db}, err
}

func (j *SQLJournal) Log(actor int64, action, target, result, ip string) {
	_, _ = j.db.Exec(`INSERT INTO audit_log(at,actor,action,target,result,ip) VALUES(?,?,?,?,?,?)`,
		time.Now().Unix(), actor, action, target, result, ip)
}

type Entry struct {
	At                         int64
	Actor                      int64
	Action, Target, Result, IP string
}

func (j *SQLJournal) Recent(limit int) ([]Entry, error) {
	rows, err := j.db.Query(`SELECT at,COALESCE(actor,0),action,COALESCE(target,''),result,COALESCE(ip,'') FROM audit_log ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.At, &e.Actor, &e.Action, &e.Target, &e.Result, &e.IP); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
