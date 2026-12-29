package governance

import "time"

type ApprovalRequest struct {
	ID                string     `json:"id"`
	RequestType       string     `json:"request_type"`
	ClientID          string     `json:"client_id"`
	ClientName        string     `json:"client_name"`
	ServiceRecordID   *string    `json:"service_record_id"`
	ServiceReference  *string    `json:"service_reference"`
	AdvanceID         *string    `json:"advance_id"`
	RequestedAmount   int64      `json:"requested_amount"`
	Currency          string     `json:"currency"`
	Reason            string     `json:"reason"`
	Status            string     `json:"status"`
	RequestedBy       string     `json:"requested_by"`
	RequestedByName   string     `json:"requested_by_name"`
	ReviewedBy        *string    `json:"reviewed_by"`
	ReviewedByName    *string    `json:"reviewed_by_name"`
	ReviewNote        *string    `json:"review_note"`
	ReviewedAt        *time.Time `json:"reviewed_at"`
	CreatedAt         time.Time  `json:"created_at"`
}

type CreateApprovalInput struct {
	RequestType     string `json:"request_type"`
	ClientID        string `json:"client_id"`
	ServiceRecordID string `json:"service_record_id"`
	AdvanceID       string `json:"advance_id"`
	RequestedAmount int64  `json:"requested_amount"`
	Currency        string `json:"currency"`
	Reason          string `json:"reason"`
}

type ReviewApprovalInput struct {
	Decision string `json:"decision"`
	Note     string `json:"note"`
}

type CreditException struct {
	ID                       string    `json:"id"`
	ApprovalRequestID        string    `json:"approval_request_id"`
	ClientID                 string    `json:"client_id"`
	ClientName               string    `json:"client_name"`
	ServiceRecordID          *string   `json:"service_record_id"`
	ServiceReference         *string   `json:"service_reference"`
	ExistingDebtUSDCents     int64     `json:"existing_debt_usd_cents"`
	OverflowAmountUSDCents   int64     `json:"overflow_amount_usd_cents"`
	ExchangeRateUsed         int64     `json:"exchange_rate_used"`
	ApprovedBy               string    `json:"approved_by"`
	ApprovedByName           string    `json:"approved_by_name"`
	ApprovedAt               time.Time `json:"approved_at"`
}

type Notification struct {
	ID              string     `json:"id"`
	NotificationType string    `json:"notification_type"`
	Title           string     `json:"title"`
	Body            string     `json:"body"`
	ReferenceType   *string    `json:"reference_type"`
	ReferenceID     *string    `json:"reference_id"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	ReadAt          *time.Time `json:"read_at"`
	ProcessedAt     *time.Time `json:"processed_at"`
}

type CreateReminderInput struct {
	ClientID         string   `json:"client_id"`
	ServiceRecordIDs []string `json:"service_record_ids"`
	TotalDueAmount   int64    `json:"total_due_amount"`
	Currency         string   `json:"currency"`
	MessageText      string   `json:"message_text"`
	ConfirmedSent    bool     `json:"confirmed_sent"`
}

type Reminder struct {
	ID               string    `json:"id"`
	ClientID         string    `json:"client_id"`
	ClientName       string    `json:"client_name"`
	TotalDueAmount   int64     `json:"total_due_amount"`
	Currency         string    `json:"currency"`
	ServiceReferences []string `json:"service_references"`
	MessageText      string    `json:"message_text"`
	ConfirmedSent    bool      `json:"confirmed_sent"`
	SentByName       string    `json:"sent_by_name"`
	CreatedAt        time.Time `json:"created_at"`
}

type CreateClosingInput struct {
	ClosingDate          string `json:"closing_date"`
	CashAccountID        string `json:"cash_account_id"`
	ActualCountedBalance int64  `json:"actual_counted_balance"`
	DiscrepancyNote      string `json:"discrepancy_note"`
}

type DailyClosing struct {
	ID                   string    `json:"id"`
	ClosingDate          string    `json:"closing_date"`
	CashAccountID        string    `json:"cash_account_id"`
	CashAccountName      string    `json:"cash_account_name"`
	Currency             string    `json:"currency"`
	OpeningBalance       int64     `json:"opening_balance"`
	TotalIn              int64     `json:"total_in"`
	TotalOut             int64     `json:"total_out"`
	TheoreticalBalance   int64     `json:"theoretical_balance"`
	ActualCountedBalance int64     `json:"actual_counted_balance"`
	Discrepancy          int64     `json:"discrepancy"`
	DiscrepancyNote      *string   `json:"discrepancy_note"`
	Status               string    `json:"status"`
	CorrectsClosingID    *string   `json:"corrects_closing_id"`
	ClosedByName         string    `json:"closed_by_name"`
	CreatedAt            time.Time `json:"created_at"`
}

type AuditLog struct {
	ID               string         `json:"id"`
	UserID           string         `json:"user_id"`
	Username         string         `json:"username"`
	DeviceID         *string        `json:"device_id"`
	Action           string         `json:"action"`
	EntityType       string         `json:"entity_type"`
	EntityID         string         `json:"entity_id"`
	BeforeData       map[string]any `json:"before_data"`
	AfterData        map[string]any `json:"after_data"`
	Reason           *string        `json:"reason"`
	ApprovalRequestID *string       `json:"approval_request_id"`
	CreatedAt        time.Time      `json:"created_at"`
}
