package ledger

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type Entry struct {
	AccountID int64
	Amount    int64
}

type transferResponse struct {
	ID        int64     `json:"id"`
	Currency  string    `json:"currency"`
	Amount    int64     `json:"amount"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (string, error) {
	tx, err := db.Begin()
	if err != nil {
		return "", fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()

	var id int64
	var createdAt time.Time
	err = tx.QueryRow(`
		INSERT INTO transfers (idempotency_key, currency, amount, status, response_body)
		VALUES ($1, $2, $3, 'succeeded', '')
		RETURNING id, created_at`,
		idempotencyKey, currency, amount,
	).Scan(&id, &createdAt)

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		tx.Rollback()

		var response string
		if err := db.QueryRow(`
			SELECT response_body FROM transfers WHERE idempotency_key = $1`,
			idempotencyKey,
		).Scan(&response); err != nil {
			return "", fmt.Errorf("replay stored response for key %q: %w", idempotencyKey, err)
		}
		return response, nil
	}
	if err != nil {
		return "", fmt.Errorf("insert transfer row: %w", err)
	}

	body := transferResponse{
		ID:        id,
		Status:    "succeeded",
		Amount:    amount,
		Currency:  currency,
		CreatedAt: createdAt,
	}

	b, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("marshal transfer response: %w", err)
	}
	bodyJSON := string(b)

	for _, entry := range entries {
		if _, err := tx.Exec(`
			INSERT INTO entries (transfer_id, account_id, amount, currency)
			VALUES ($1, $2, $3, $4)`,
			id, entry.AccountID, entry.Amount, currency,
		); err != nil {
			return "", fmt.Errorf("insert entry for account %d: %w", entry.AccountID, err)
		}
	}

	if _, err := tx.Exec(`
		UPDATE transfers SET response_body = $1 WHERE id = $2`,
		bodyJSON, id,
	); err != nil {
		return "", fmt.Errorf("store response body for transfer %d: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit transfer %d: %w", id, err)
	}

	return bodyJSON, nil
}
