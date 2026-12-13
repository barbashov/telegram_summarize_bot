package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrUpdateQueueFull = errors.New("telegram command queue is full")

type UpdateJob struct {
	ID       int64
	Attempts int
	Payload  []byte
}

func (db *DB) QueueUpdate(ctx context.Context, id, chatID int64, payload []byte) error {
	result, err := db.conn.ExecContext(ctx, `INSERT OR IGNORE INTO update_jobs
		(update_id, chat_id, payload, created_at)
		SELECT ?, ?, ?, ? WHERE (SELECT COUNT(*) FROM update_jobs WHERE payload IS NOT NULL) < 512`,
		id, chatID, payload, time.Now().Unix())
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 0 {
		return err
	}
	var exists bool
	if err := db.conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM update_jobs WHERE update_id=?)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrUpdateQueueFull
	}
	return nil
}

func (db *DB) PendingUpdates(ctx context.Context, limit int) ([]UpdateJob, error) {
	rows, err := db.conn.QueryContext(ctx, `SELECT update_id,payload,attempts FROM update_jobs j
 WHERE payload IS NOT NULL AND next_at<=? AND NOT EXISTS (
 SELECT 1 FROM update_jobs earlier WHERE earlier.chat_id=j.chat_id AND earlier.payload IS NOT NULL
 AND (earlier.created_at,earlier.update_id)<(j.created_at,j.update_id))
 ORDER BY created_at,update_id LIMIT ?`, time.Now().Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var jobs []UpdateJob
	for rows.Next() {
		var job UpdateJob
		if err := rows.Scan(&job.ID, &job.Payload, &job.Attempts); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (db *DB) FinishUpdate(ctx context.Context, id int64) error {
	_, err := db.conn.ExecContext(ctx, `UPDATE update_jobs SET payload=NULL WHERE update_id=?`, id)
	return err
}

func (db *DB) PruneUpdates(ctx context.Context) error {
	_, err := db.conn.ExecContext(ctx, `DELETE FROM update_jobs WHERE created_at < ?`, time.Now().Add(-48*time.Hour).Unix())
	return err
}

func (db *DB) ApplyMessageEdit(ctx context.Context, groupID, messageID int64, text string, date, updateID int64, photos []PhotoRecord) error {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	err = tx.QueryRowContext(ctx, `UPDATE messages SET text=?, edit_date=?, edit_update_id=?
		WHERE group_id=? AND tg_message_id=? AND (edit_date, edit_update_id) < (?, ?)
		AND EXISTS(SELECT 1 FROM allowed_groups WHERE group_id=?) RETURNING id`,
		text, date, updateID, groupID, messageID, date, updateID, groupID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM message_photos WHERE message_id=?`, id); err != nil {
		return err
	}
	if err := addPhotos(ctx, tx, id, photos); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) RetryUpdate(ctx context.Context, id int64, next time.Time) error {
	_, err := db.conn.ExecContext(ctx, `UPDATE update_jobs SET attempts=attempts+1,next_at=? WHERE update_id=? AND payload IS NOT NULL`, next.Unix(), id)
	return err
}

func (db *DB) UpdatePending(ctx context.Context, id int64) (bool, error) {
	var pending bool
	err := db.conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM update_jobs WHERE update_id=? AND payload IS NOT NULL AND next_at<=?)`, id, time.Now().Unix()).Scan(&pending)
	return pending, err
}

type QueueStats struct {
	Commands, Deliveries, Retries, Fallbacks, Delivered, Failed int
	OldestSeconds                                               int64
}

func (db *DB) QueueStats(ctx context.Context) (QueueStats, error) {
	var s QueueStats
	err := db.conn.QueryRowContext(ctx, `SELECT count(*),coalesce(unixepoch()-min(created_at),0),
 (SELECT count(*) FROM summary_deliveries) FROM update_jobs WHERE payload IS NOT NULL`).Scan(&s.Commands, &s.OldestSeconds, &s.Deliveries)
	if err != nil {
		return s, err
	}
	err = db.conn.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE metric='delivery_retry'),count(*) FILTER(WHERE metric='delivery_plain'),
 count(*) FILTER(WHERE metric='summary_delivered'),count(*) FILTER(WHERE metric='summary_failed')
 FROM bot_events WHERE timestamp>=?`, time.Now().UTC().Add(-24*time.Hour)).Scan(&s.Retries, &s.Fallbacks, &s.Delivered, &s.Failed)
	return s, err
}
