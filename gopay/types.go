package gopay

import "time"

// Transaction is a validated GoPay QRIS transaction; Amount is integer rupiah.
// It represents provider data, without invoices, orders or payment matching.
type Transaction struct {
	ID         string    `json:"id"`
	AccountID  string    `json:"account_id"`
	Amount     int64     `json:"amount"`
	Currency   string    `json:"currency"`
	Status     string    `json:"status"`
	OccurredAt time.Time `json:"occurred_at"`
	Reference  string    `json:"reference,omitempty"`
}

type Page struct {
	Transactions []Transaction `json:"transactions"`
	NextCursor   string        `json:"next_cursor"`
}
