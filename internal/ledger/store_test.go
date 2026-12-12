package ledger

import (
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/xylonc/Go-Payment-Ledger/internal/config"
)

func TestConcurrentIdempotency(t *testing.T) {
	db, err := sql.Open("pgx", config.DatabaseURL())
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		t.Fatalf("ping database: %v", err)
	}

	//idempotency key generated using timer so its unique each test run
	key := fmt.Sprintf("concurrency-%d", time.Now().UnixNano())

	entries := []Entry{
		{AccountID: 1, Amount: -500},
		{AccountID: 2, Amount: 500},
	}

	const n = 50
	var wg sync.WaitGroup

	bodies := make([]string, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			body, _, err := InsertTransfer(db, key, "SGD", 500, entries)
			if err != nil {
				t.Errorf("goroutine %d: %v", i, err)
				return
			}
			bodies[i] = body
		}()
	}

	wg.Wait()

	var transferCount int
	if err := db.QueryRow(`
		SELECT COUNT(*) FROM transfers WHERE idempotency_key = $1`,
		key,
	).Scan(&transferCount); err != nil {
		t.Fatalf("count transfers: %v", err)
	}
	//assert only 1 transfer created
	if transferCount != 1 {
		t.Fatalf("got %d transfer rows for key %q, want 1", transferCount, key)
	}

	var transferID int64
	if err := db.QueryRow(`
		SELECT id FROM transfers WHERE idempotency_key = $1`,
		key,
	).Scan(&transferID); err != nil {
		t.Fatalf("fetch transfer id: %v", err)
	}

	var entryCount int
	if err := db.QueryRow(`
		SELECT COUNT(*) FROM entries WHERE transfer_id = $1`,
		transferID,
	).Scan(&entryCount); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	//assert only 2 entries
	if entryCount != 2 {
		t.Errorf("got %d entries for transfer %d, want 2", entryCount, transferID)
	}

	if bodies[0] == "" {
		t.Fatalf("goroutine 0 produced no body")
	}
	for i, body := range bodies {
		//asert the response body for all same as the first one created
		//not building new bodies but returning the original
		if body != bodies[0] {
			t.Errorf("goroutine %d body differs:\n got  %s\n want %s", i, body, bodies[0])
		}
	}
}
