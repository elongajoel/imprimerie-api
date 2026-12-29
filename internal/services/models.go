package services

import "time"

type ServiceRecord struct {
	ID           string     `json:"id"`
	Reference    string     `json:"reference"`
	ClientID     *string    `json:"client_id"`
	ClientName   *string    `json:"client_name"`
	InvoiceID    *string    `json:"invoice_id"`
	Description  string     `json:"description"`
	Quantity     int        `json:"quantity"`
	UnitPrice    int64      `json:"unit_price"`
	TotalAmount  int64      `json:"total_amount"`
	PaidAmount   int64      `json:"paid_amount"`
	Balance      int64      `json:"balance"`
	Currency     string     `json:"currency"`
	Status       string     `json:"status"`
	DeliveredAt  *time.Time `json:"delivered_at"`
	DueDate      *string    `json:"due_date"`
	SyncStatus   string     `json:"sync_status"`
	CreatedAt    time.Time  `json:"created_at"`
	IsOverdue    bool       `json:"is_overdue"`
	DaysOverdue  int        `json:"days_overdue"`
}

type Invoice struct {
	ID                 string          `json:"id"`
	InvoiceNumber      string          `json:"invoice_number"`
	ClientID           *string         `json:"client_id"`
	ClientNameSnapshot string          `json:"client_name_snapshot"`
	Currency           string          `json:"currency"`
	Notes              *string         `json:"notes"`
	IssuedAt           time.Time       `json:"issued_at"`
	TotalAmount        int64           `json:"total_amount"`
	CreatedBy          string          `json:"created_by"`
	Services           []ServiceRecord `json:"services,omitempty"`
}

const (
	StatusUnpaid    = "UNPAID"
	StatusPartial   = "PARTIAL"
	StatusPaid      = "PAID"
	StatusCancelled = "CANCELLED"

	SyncProvisional = "PROVISIONAL"
	SyncConfirmed   = "CONFIRMED"

	CurrencyUSD = "USD"
	CurrencyCDF = "CDF"
)
