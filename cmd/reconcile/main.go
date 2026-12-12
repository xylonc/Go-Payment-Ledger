package main

import (
	"database/sql"
	"log"
	"os"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/xylonc/Go-Payment-Ledger/internal/ledger"
	"github.com/xylonc/Go-Payment-Ledger/internal/config"

)

func main() {
	db, err := sql.Open("pgx", config.DatabaseURL())
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		log.Fatal(err)
	}

	clean := true

	bad, err := ledger.Unbalanced(db)
	if err!= nil{
		log.Fatalf("check unbalanced transfers: %v", err)
	}
	for _, d := range bad {
		log.Printf("transfer %d entries sum to %d, want 0", d.TransferID, d.Sum)
		clean = false
	}

	transfersNoEntry, err := ledger.TransferNoEntries(db)
	if err!= nil{
		log.Fatalf("check no entry transfers: %v", err)
	}
	for _, d := range transfersNoEntry {
		log.Printf("transfer %d has no entries", d)
		clean = false
	}

	if !clean{
		os.Exit(1)
	}

	log.Println("reconcile: no discrepancies found")
	os.Exit(0)
	//technically dont need as main natrually exits with 0
}