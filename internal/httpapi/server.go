package httpapi

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/xylonc/Go-Payment-Ledger/internal/ledger"
)

// lowercase first letter since no one outside this package needs it
type createTransferRequest struct {
	FromAccountID int64  `json:"from_account_id"`
	ToAccountID   int64  `json:"to_account_id"`
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
}

type Server struct {
	db *sql.DB
}

type transferResponse struct {
	ID        int64     `json:"id"`
	Currency  string    `json:"currency"`
	Amount    int64     `json:"amount"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type balanceResponse struct {
	AccountID int64 `json:"account_id"`
	Balance   int64 `json:"balance"`
}

var allowedCurrencies = map[string]bool{
	"SGD": true,
	"USD": true,
	"MYR": true,
}

func NewServer(db *sql.DB) *Server {
	return &Server{db: db}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux() //Go's built in router
	mux.HandleFunc("POST /transfers", s.handleCreateTransfer)
	mux.HandleFunc("GET /transfers/{id}", s.handleGetTransfer)
	mux.HandleFunc("GET /accounts/{id}/balance", s.handleGetBalance)
	//mux builds to lookup table, pattern in (POST/...) handler out

	return mux
}

func (s *Server) handleCreateTransfer(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		http.Error(w, "Idempotency-Key header required", http.StatusBadRequest)
		return
	}
	var req createTransferRequest
	//decode writes into variable so needs the address
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if req.FromAccountID == req.ToAccountID {
		http.Error(w, "from_account_id and to_account_id must differ", http.StatusBadRequest)
		return
	}
	if req.Amount <= 0 {
		http.Error(w, "amount cannot be negative", http.StatusBadRequest)
		return
	}
	if !allowedCurrencies[req.Currency] {
		http.Error(w, "unsupported currency", http.StatusBadRequest)
		return
	}
	if req.FromAccountID <= 0 || req.ToAccountID <= 0 {
		http.Error(w, "account ids must be positive", http.StatusBadRequest)
		return
	}

	entries := []ledger.Entry{
		{AccountID: req.FromAccountID, Amount: -req.Amount},
		{AccountID: req.ToAccountID, Amount: req.Amount},
	}

	body, replayed, err := ledger.InsertTransfer(s.db, key, req.Currency, req.Amount, entries)
	if err != nil {
		//we log it instead of displaying the error message
		log.Printf("create transfer: %v", err)
		//we dont return error as might have the tables etc not to be shown to user
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write([]byte(body))
}

func (s *Server) handleGetTransfer(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid transfer id", http.StatusBadRequest)
		return
	}
	t, found, err := ledger.GetTransfer(s.db, id)
	if err != nil {
		log.Printf("get transfer %d: %v", id, err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "ID not found", http.StatusNotFound)
		return
	}

	resp := transferResponse{
		ID:        t.ID,
		Currency:  t.Currency,
		Amount:    t.Amount,
		Status:    t.Status,
		CreatedAt: t.CreatedAt,
	}

	b, err := json.Marshal(resp)
	if err != nil {
		log.Printf("marshal transfer %d: %v", id, err)
		http.Error(w, "internal", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(b)

}

func (s *Server) handleGetBalance(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid account id", http.StatusBadRequest)
		return
	}

	sum, found, err := ledger.GetBalance(s.db, id)
	if err != nil {
		log.Printf("get balance of accountID %d: %v", id, err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	if !found {
		http.Error(w, "ID not found", http.StatusNotFound)
		return
	}

	resp := balanceResponse{AccountID: id, Balance: sum}

	b, err := json.Marshal(resp)
	if err != nil {
		log.Printf("marshal balance for account %d: %v", id, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(b)

}
