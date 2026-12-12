package config

import "os"

// DefaultDatabaseURL is the local setup: Postgres over its Unix socket, database "ledger".
const DefaultDatabaseURL = "postgres:///ledger?host=/var/run/postgresql"

// DatabaseURL returns $DATABASE_URL if it is set, otherwise the local default.
func DatabaseURL() string {
	if url := os.Getenv("DATABASE_URL"); url != "" {
		return url
	}
	return DefaultDatabaseURL
}