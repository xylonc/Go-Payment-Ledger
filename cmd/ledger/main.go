package main

import (
	"database/sql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/xylonc/Go-Payment-Ledger/internal/ledger"
	"log"
)

func main() {
	db, err := sql.Open("pgx", "postgres:///ledger?host=/var/run/postgresql")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		log.Fatal(err)
	}

	entries := []ledger.Entry{
		{AccountID: 1, Amount: -500},
		{AccountID: 2, Amount: 500},
	}

	id, err := ledger.InsertTransfer(db, "test-key-2", "SGD", 500, entries)
	if err != nil {
		log.Fatal(err)
	}

	log.Println("Inserted transfer", id)
}
