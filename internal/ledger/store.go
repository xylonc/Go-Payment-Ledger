package ledger

import (
	"database/sql"
)

type Entry struct {
	AccountID int64
	Amount    int64
}

func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRow(`
		INSERT INTO transfers(idempotency_key , currency , amount , status , response_body)
		VALUES($1 , $2 , $3 , 'succeeded' , '')
		RETURNING id`,
		idempotencyKey, currency, amount,
	).Scan(&id)
	if err != nil {
		return 0, err
	}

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
	err = tx.Commit()
	if err != nil {
		return 0, err
	}
	return id, nil
}
