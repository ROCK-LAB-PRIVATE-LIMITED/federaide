/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/sqlitedriver"
)

type CheckpointState struct {
	ThreadID string
	Step     int
	Messages []llm.Message
}

type ToolResultRecord struct {
	ID        int64
	SessionID string
	AgentName string
	ToolName  string
	Args      string
	Output    string
	Timestamp string
	IsPublic  bool
}

type DB struct {
	mu   sync.Mutex
	conn *sql.DB
	path string
}

func Open(dbPath string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	conn, err := sql.Open(sqlitedriver.Name, dbPath)
	if err != nil {
		return nil, err
	}
	// Single open connection avoids SQLITE_BUSY across concurrent agent goroutines.
	conn.SetMaxOpenConns(1)
	if err := conn.Ping(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=60000;",
	} {
		if _, err := conn.Exec(pragma); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	d := &DB{conn: conn, path: dbPath}
	if err := d.initSchema(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) initSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS checkpoints (
			thread_id TEXT NOT NULL,
			checkpoint_id TEXT NOT NULL,
			step INTEGER NOT NULL DEFAULT 0,
			messages_json TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (thread_id, checkpoint_id)
		);`,
		`CREATE TABLE IF NOT EXISTS writes (
			thread_id TEXT NOT NULL,
			checkpoint_id TEXT NOT NULL,
			task_id TEXT NOT NULL,
			idx INTEGER NOT NULL,
			channel TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (thread_id, checkpoint_id, task_id, idx)
		);`,
		`CREATE TABLE IF NOT EXISTS global_tool_results (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT,
			agent_name TEXT,
			tool_name TEXT,
			args TEXT,
			output TEXT,
			timestamp TEXT,
			is_public INTEGER DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS schedule_claims (
			job_id TEXT PRIMARY KEY,
			occurrence INTEGER NOT NULL
		);`,
	}
	for _, s := range stmts {
		if _, err := d.conn.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

// ClaimScheduleRun prevents two Fedlite processes sharing the team database
// from executing the same occurrence. Only the latest claim per job is kept.
func (d *DB) ClaimScheduleRun(id string, occurrence int64) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	result, err := d.conn.Exec(`INSERT INTO schedule_claims (job_id, occurrence) VALUES (?, ?)
		ON CONFLICT(job_id) DO UPDATE SET occurrence = excluded.occurrence
		WHERE excluded.occurrence > schedule_claims.occurrence`, id, occurrence)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (d *DB) FlushWAL() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil {
		return nil
	}
	_, err := d.conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	return err
}

// Reconnect initializes the new database before running prepare and replacing
// the current connection. A failure in either step leaves the current DB usable.
func (d *DB) Reconnect(newPath string, prepare func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	next, err := Open(newPath)
	if err != nil {
		return err
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			_ = next.Close()
			return err
		}
	}
	if d.conn != nil {
		_, _ = d.conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
		_ = d.conn.Close()
	}
	d.conn = next.conn
	d.path = next.path
	return nil
}

func (d *DB) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil {
		return d.conn.Close()
	}
	return nil
}

func (d *DB) GetCheckpoint(threadID string) (*CheckpointState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	row := d.conn.QueryRow(
		`SELECT step, messages_json FROM checkpoints WHERE thread_id = ? ORDER BY rowid DESC LIMIT 1`,
		threadID,
	)
	var step int
	var msgJSON string
	err := row.Scan(&step, &msgJSON)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var msgs []llm.Message
	if err := json.Unmarshal([]byte(msgJSON), &msgs); err != nil {
		return nil, err
	}
	return &CheckpointState{
		ThreadID: threadID,
		Step:     step,
		Messages: msgs,
	}, nil
}

func (d *DB) PutCheckpoint(threadID string, step int, messages []llm.Message) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	cpID := fmt.Sprintf("cp_%d_%d", time.Now().UnixNano(), step)
	_, err = d.conn.Exec(
		`INSERT INTO checkpoints (thread_id, checkpoint_id, step, messages_json) VALUES (?, ?, ?, ?)`,
		threadID, cpID, step, string(b),
	)
	return err
}

func (d *DB) RecordWrite(threadID, checkpointID, taskID string, idx int, channel string, val any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = d.conn.Exec(
		`INSERT OR REPLACE INTO writes (thread_id, checkpoint_id, task_id, idx, channel, value) VALUES (?, ?, ?, ?, ?, ?)`,
		threadID, checkpointID, taskID, idx, channel, string(b),
	)
	return err
}

func (d *DB) DeleteThreadCheckpoints(threadIDPrefix string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	like := threadIDPrefix + "%"
	if _, err := d.conn.Exec(`DELETE FROM checkpoints WHERE thread_id = ? OR thread_id LIKE ?`, threadIDPrefix, like); err != nil {
		return err
	}
	_, err := d.conn.Exec(`DELETE FROM writes WHERE thread_id = ? OR thread_id LIKE ?`, threadIDPrefix, like)
	return err
}

// DeleteSessionCheckpoints makes a restored chat hydrate from its saved history.
func (d *DB) DeleteSessionCheckpoints(sessionID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	prefix := sessionID + "_"
	// The byte after '_' bounds the range of thread IDs with this prefix.
	end := sessionID + string('_'+1)
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM checkpoints WHERE thread_id >= ? AND thread_id < ?`, prefix, end); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM writes WHERE thread_id >= ? AND thread_id < ?`, prefix, end); err != nil {
		return err
	}
	return tx.Commit()
}

// PurgeCheckpoints mirrors toolbox.purge_db_checkpoints (preserves global_tool_results).
func (d *DB) PurgeCheckpoints() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, q := range []string{
		`DELETE FROM checkpoints;`,
		`DELETE FROM writes;`,
		`PRAGMA wal_checkpoint(TRUNCATE);`,
		`VACUUM;`,
		`PRAGMA wal_checkpoint(TRUNCATE);`,
	} {
		if _, err := d.conn.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) InsertToolResult(sessionID, agentName, toolName, args, output, ts string, isPublic bool) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	pub := 0
	if isPublic {
		pub = 1
	}
	res, err := d.conn.Exec(
		`INSERT INTO global_tool_results (session_id, agent_name, tool_name, args, output, timestamp, is_public) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		sessionID, agentName, toolName, args, output, ts, pub,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) InsertToolResultIgnore(id int64, sessionID, agentName, toolName, args, output, ts string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec(
		`INSERT OR IGNORE INTO global_tool_results (id, session_id, agent_name, tool_name, args, output, timestamp, is_public) VALUES (?, ?, ?, ?, ?, ?, ?, 0)`,
		id, sessionID, agentName, toolName, args, output, ts,
	)
	return err
}

func (d *DB) GetToolResult(id int64, sessionID string) (ToolResultRecord, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	row := d.conn.QueryRow(
		`SELECT id, session_id, agent_name, tool_name, args, output, timestamp, is_public FROM global_tool_results WHERE id = ? AND session_id = ?`,
		id, sessionID,
	)
	var rec ToolResultRecord
	var pub int
	err := row.Scan(&rec.ID, &rec.SessionID, &rec.AgentName, &rec.ToolName, &rec.Args, &rec.Output, &rec.Timestamp, &pub)
	if err == sql.ErrNoRows {
		return ToolResultRecord{}, false, nil
	}
	if err != nil {
		return ToolResultRecord{}, false, err
	}
	rec.IsPublic = pub == 1
	return rec, true, nil
}

func (d *DB) GetToolResultMeta(id int64) (isPublic bool, ts, args string, found bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var pub int
	err := d.conn.QueryRow(`SELECT is_public, timestamp, args FROM global_tool_results WHERE id = ?`, id).Scan(&pub, &ts, &args)
	if err != nil {
		return false, "", "", false
	}
	return pub == 1, ts, args, true
}

func (d *DB) ToggleToolResultVisibility(id int64, sessionID string) (ToolResultRecord, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var rec ToolResultRecord
	var pub int
	err := d.conn.QueryRow(
		`SELECT id, session_id, agent_name, tool_name, args, output, timestamp, is_public FROM global_tool_results WHERE id = ? AND session_id = ?`,
		id, sessionID,
	).Scan(&rec.ID, &rec.SessionID, &rec.AgentName, &rec.ToolName, &rec.Args, &rec.Output, &rec.Timestamp, &pub)
	if err == sql.ErrNoRows {
		return ToolResultRecord{}, false, nil
	}
	if err != nil {
		return ToolResultRecord{}, false, err
	}
	newPub := 1
	if pub == 1 {
		newPub = 0
	}
	if _, err := d.conn.Exec(`UPDATE global_tool_results SET is_public = ? WHERE id = ? AND session_id = ?`, newPub, id, sessionID); err != nil {
		return ToolResultRecord{}, false, err
	}
	rec.IsPublic = newPub == 1
	return rec, true, nil
}
