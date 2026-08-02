package ledger

import (
	"database/sql"
	"encoding/json"
	"time"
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

func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	var createdAt time.Time
	err = tx.QueryRow(`
		INSERT INTO transfers(idempotency_key , currency , amount , status , response_body)
		VALUES($1 , $2 , $3 , 'succeeded' , '')
		RETURNING id , created_at`,
		idempotencyKey, currency, amount,
	).Scan(&id, &createdAt)
	if err != nil {
		return 0, err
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
		return 0, err
	}
	bodyJSON := string(b)

	for _, entry := range entries {
		_, err = tx.Exec(`
			INSERT INTO entries (transfer_id , account_id , amount , currency)
			VALUES ($1 , $2 , $3 , $4)`,
			id, entry.AccountID, entry.Amount, currency,
		)
		if err != nil {
			return 0, err
		}
	}
	_, err = tx.Exec(`
	UPDATE transfers SET response_body = $1 WHERE id = $2`,
		bodyJSON, id)
	if err != nil {
		return 0, err
	}
	err = tx.Commit()
	if err != nil {
		return 0, err
	}
	return id, nil
}
