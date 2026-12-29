package treasury

import "time"

type Actor struct {
	UserID   string
	DeviceID *string
}

type Payment struct {
	ID                  string              `json:"id"`
	ClientID            *string             `json:"client_id"`
	ClientName          *string             `json:"client_name"`
	CashAccountID       string              `json:"cash_account_id"`
	ReceivedAmount      int64               `json:"received_amount"`
	ReceivedCurrency    string              `json:"received_currency"`
	ExchangeRateApplied *int64              `json:"exchange_rate_applied"`
	Status              string              `json:"status"`
	SyncStatus          string              `json:"sync_status"`
	PaidAt              time.Time           `json:"paid_at"`
	CreatedBy           string              `json:"created_by"`
	CreatedAt           time.Time           `json:"created_at"`
	ReversedAt          *time.Time          `json:"reversed_at"`
	ReversedBy          *string             `json:"reversed_by"`
	ReversalReason      *string             `json:"reversal_reason"`
	Allocations         []PaymentAllocation `json:"allocations,omitempty"`
	Advance             *Advance            `json:"advance,omitempty"`
}

type PaymentAllocation struct {
	ID                    string  `json:"id"`
	PaymentID             string  `json:"payment_id"`
	ServiceRecordID       string  `json:"service_record_id"`
	ServiceReference      *string `json:"service_reference"`
	DebtSettledAmount     int64   `json:"debt_settled_amount"`
	DebtCurrency          string  `json:"debt_currency"`
	ReceivedPortionAmount int64   `json:"received_portion_amount"`
}

type Advance struct {
	ID              string    `json:"id"`
	ClientID        string    `json:"client_id"`
	ClientName      *string   `json:"client_name"`
	SourcePaymentID string    `json:"source_payment_id"`
	InitialAmount   int64     `json:"initial_amount"`
	RemainingAmount int64     `json:"remaining_amount"`
	Currency        string    `json:"currency"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type AdvanceMovement struct {
	ID                  string    `json:"id"`
	AdvanceID           string    `json:"advance_id"`
	MovementType        string    `json:"movement_type"`
	AdvanceAmountUsed   int64     `json:"advance_amount_used"`
	ServiceRecordID     *string   `json:"service_record_id"`
	ServiceReference    *string   `json:"service_reference"`
	DebtSettledAmount   *int64    `json:"debt_settled_amount"`
	DebtCurrency        *string   `json:"debt_currency"`
	ExchangeRateApplied *int64    `json:"exchange_rate_applied"`
	CashAccountID       *string   `json:"cash_account_id"`
	ApprovalRequestID   *string   `json:"approval_request_id"`
	CreatedBy           string    `json:"created_by"`
	CreatedAt           time.Time `json:"created_at"`
}

type Expense struct {
	ID               string    `json:"id"`
	Category         string    `json:"category"`
	Description      string    `json:"description"`
	Amount           int64     `json:"amount"`
	Currency         string    `json:"currency"`
	CashAccountID    string    `json:"cash_account_id"`
	ReceiptReference *string   `json:"receipt_reference"`
	Status           string    `json:"status"`
	SyncStatus       string    `json:"sync_status"`
	SpentAt          time.Time `json:"spent_at"`
	CreatedBy        string    `json:"created_by"`
	CreatedAt        time.Time `json:"created_at"`
}

type Transfer struct {
	ID                  string    `json:"id"`
	FromAccountID       string    `json:"from_account_id"`
	ToAccountID         string    `json:"to_account_id"`
	AmountOut           int64     `json:"amount_out"`
	AmountIn            int64     `json:"amount_in"`
	ExchangeRateApplied *int64    `json:"exchange_rate_applied"`
	Note                *string   `json:"note"`
	TransferredAt       time.Time `json:"transferred_at"`
	CreatedBy           string    `json:"created_by"`
}

type CashTransaction struct {
	ID                    string    `json:"id"`
	CashAccountID         string    `json:"cash_account_id"`
	Direction             string    `json:"direction"`
	Amount                int64     `json:"amount"`
	SourceType            string    `json:"source_type"`
	SourceID              string    `json:"source_id"`
	ReversesTransactionID *string   `json:"reverses_transaction_id"`
	OccurredAt            time.Time `json:"occurred_at"`
	CreatedBy             string    `json:"created_by"`
}

type UseAdvanceResult struct {
	Advance  Advance         `json:"advance"`
	Movement AdvanceMovement `json:"movement"`
	Service  AdvanceSettledService `json:"service"`
}

type AdvanceSettledService struct {
	ID          string `json:"id"`
	Reference   string `json:"reference"`
	PaidAmount  int64  `json:"paid_amount"`
	TotalAmount int64  `json:"total_amount"`
	Status      string `json:"status"`
}
