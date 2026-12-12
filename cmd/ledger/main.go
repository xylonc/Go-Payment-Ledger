package main

import (
	"database/sql"
	"log"
	"net/http"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/xylonc/Go-Payment-Ledger/internal/httpapi"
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

	srv := httpapi.NewServer(db)

	log.Println("listening on :8080")
	if err := http.ListenAndServe(":8080", srv.Routes()); err != nil {
		log.Fatal(err)
	}
}
