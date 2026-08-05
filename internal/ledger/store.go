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

type Transfer struct {
	ID        int64
	Amount    int64
	Currency  string
	Status    string
	CreatedAt time.Time
}

func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (string, bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return "", false, fmt.Errorf("begin transaction: %w", err)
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
			return "", false, fmt.Errorf("replay stored response for key %q: %w", idempotencyKey, err)
			//even though on replay path, this path means there is an error
			//so an error means the results from this path should not be read so we put false as a safe answer
		}
		return response, true, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("insert transfer row: %w", err)
	}

	body := transferResponse{
		ID:        id,
		Status:    "succeeded",
		Amount:    amount,
		Currency:  currency,
		CreatedAt: createdAt,
	}
	//Turns a Go value into JSON bytes.
	// b is []byte containing: {"id":,"currency":"","amount":,...}
	b, err := json.Marshal(body)
	if err != nil {
		return "", false, fmt.Errorf("marshal transfer response: %w", err)
	}
	bodyJSON := string(b)
	// the database saves the response body as text so need convert JSON to text with string
	for _, entry := range entries {
		if _, err := tx.Exec(`
			INSERT INTO entries (transfer_id, account_id, amount, currency)
			VALUES ($1, $2, $3, $4)`,
			id, entry.AccountID, entry.Amount, currency,
		); err != nil {
			return "", false, fmt.Errorf("insert entry for account %d: %w", entry.AccountID, err)
		}
	}

	if _, err := tx.Exec(`
		UPDATE transfers SET response_body = $1 WHERE id = $2`,
		bodyJSON, id,
	); err != nil {
		return "", false, fmt.Errorf("store response body for transfer %d: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("commit transfer %d: %w", id, err)
	}

	return bodyJSON, false, nil
}

func GetTransfer(db *sql.DB, id int64) (Transfer, bool, error) {
	var t Transfer
	err := db.QueryRow(`
		SELECT id, amount, currency, status, created_at
		FROM transfers WHERE id = $1`,
		id,
	).Scan(&t.ID, &t.Amount, &t.Currency, &t.Status, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Transfer{}, false, nil
	}

	if err != nil {
		return Transfer{}, false, fmt.Errorf("query transfer %d: %w", id, err)
	}
	return t, true, nil
}

func GetBalance(db *sql.DB , accountID int64) (int64, bool, error){
	var sum int64
	var exists int
	err := db.QueryRow(`
		SELECT 1 FROM accounts 
		WHERE id = $1`, accountID,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("check account %d exists: %w", accountID, err)
	}
	err = db.QueryRow(`SELECT COALESCE(SUM(amount),0) FROM entries WHERE account_id = $1`,
		accountID,
	).Scan(&sum)
	if err != nil{
		return 0, false, fmt.Errorf("sum entries for account %d: %w", accountID, err)
	}

	return sum, true, nil
}