package reports

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	Pool     *pgxpool.Pool
	Location *time.Location
}

type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

type CurrencyTotals struct {
	Currency        string `json:"currency"`
	Revenue         int64  `json:"revenue"`
	Receipts        int64  `json:"receipts"`
	Expenses        int64  `json:"expenses"`
	AdvanceRefunds  int64  `json:"advance_refunds"`
	NetCashFlow     int64  `json:"net_cash_flow"`
	Receivables     int64  `json:"receivables"`
	ReceivableCount int64  `json:"receivable_count"`
	Overdue         int64  `json:"overdue"`
	OverdueCount    int64  `json:"overdue_count"`
	Advances        int64  `json:"advances_outstanding"`
}

type Dashboard struct {
	Date        string           `json:"date"`
	Currencies  []CurrencyTotals `json:"currencies"`
	Clients     int64            `json:"clients"`
	ServicesToday int64          `json:"services_today"`
	PaymentsToday int64          `json:"payments_today"`
}

type PeriodReport struct {
	Period     string           `json:"period"`
	Currencies []CurrencyTotals `json:"currencies"`
}

type Summary struct {
	From     string         `json:"from"`
	To       string         `json:"to"`
	GroupBy  string         `json:"group_by"`
	Periods  []PeriodReport `json:"periods"`
}

func (s *Service) dayBounds(from, to string) (time.Time, time.Time, error) {
	if from == "" || to == "" {
		now := time.Now().In(s.Location)
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.Location)
		if to == "" {
			to = today.Format("2006-01-02")
		}
		if from == "" {
			from = today.Format("2006-01-02")
		}
	}
	start, err := time.ParseInLocation("2006-01-02", from, s.Location)
	if err != nil {
		return time.Time{}, time.Time{}, &ValidationError{Message: "date de début invalide (AAAA-MM-JJ)"}
	}
	endDay, err := time.ParseInLocation("2006-01-02", to, s.Location)
	if err != nil {
		return time.Time{}, time.Time{}, &ValidationError{Message: "date de fin invalide (AAAA-MM-JJ)"}
	}
	if endDay.Before(start) {
		return time.Time{}, time.Time{}, &ValidationError{Message: "la date de fin doit être postérieure à la date de début"}
	}
	return start, endDay.AddDate(0, 0, 1), nil
}

func (s *Service) Dashboard(ctx context.Context, date string) (*Dashboard, error) {
	start, end, err := s.dayBounds(date, date)
	if err != nil {
		return nil, err
	}

	currencies := map[string]*CurrencyTotals{
		"USD": {Currency: "USD"},
		"CDF": {Currency: "CDF"},
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT ca.currency,
		       COALESCE(SUM(ct.amount) FILTER (WHERE ct.source_type = 'PAYMENT' AND ct.direction = 'IN'), 0),
		       COALESCE(SUM(ct.amount) FILTER (WHERE ct.source_type = 'EXPENSE' AND ct.direction = 'OUT'), 0),
		       COALESCE(SUM(ct.amount) FILTER (WHERE ct.source_type = 'ADVANCE_REFUND' AND ct.direction = 'OUT'), 0),
		       COALESCE(SUM(CASE WHEN ct.direction = 'IN' THEN ct.amount ELSE -ct.amount END), 0)
		FROM cash_transactions ct
		JOIN cash_accounts ca ON ca.id = ct.cash_account_id
		WHERE ct.occurred_at >= $1 AND ct.occurred_at < $2
		GROUP BY ca.currency`, start, end)
	if err != nil {
		return nil, fmt.Errorf("calculer les flux de caisse: %w", err)
	}
	for rows.Next() {
		var (
			currency string
			r, e, a, net int64
		)
		if err := rows.Scan(&currency, &r, &e, &a, &net); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire un flux de caisse: %w", err)
		}
		c := currencies[currency]
		if c == nil {
			c = &CurrencyTotals{Currency: currency}
			currencies[currency] = c
		}
		c.Receipts = r
		c.Expenses = e
		c.AdvanceRefunds = a
		c.NetCashFlow = net
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calculer les flux de caisse: %w", err)
	}

	rows, err = s.Pool.Query(ctx, `
		SELECT currency, COALESCE(SUM(total_amount), 0)
		FROM service_records
		WHERE status <> 'CANCELLED'
		  AND COALESCE(delivered_at, created_at) >= $1
		  AND COALESCE(delivered_at, created_at) < $2
		GROUP BY currency`, start, end)
	if err != nil {
		return nil, fmt.Errorf("calculer le chiffre d'affaires: %w", err)
	}
	for rows.Next() {
		var (
			currency string
			revenue  int64
		)
		if err := rows.Scan(&currency, &revenue); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire le chiffre d'affaires: %w", err)
		}
		if c := currencies[currency]; c != nil {
			c.Revenue = revenue
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calculer le chiffre d'affaires: %w", err)
	}

	todayDate := start.Format("2006-01-02")
	rows, err = s.Pool.Query(ctx, `
		SELECT currency,
		       COALESCE(SUM(total_amount - paid_amount), 0), COUNT(*),
		       COALESCE(SUM(total_amount - paid_amount) FILTER (WHERE due_date IS NOT NULL AND due_date < $1::date), 0),
		       COUNT(*) FILTER (WHERE due_date IS NOT NULL AND due_date < $1::date)
		FROM service_records
		WHERE status NOT IN ('PAID', 'CANCELLED')
		GROUP BY currency`, todayDate)
	if err != nil {
		return nil, fmt.Errorf("calculer les créances: %w", err)
	}
	for rows.Next() {
		var (
			currency string
			receivables, overdue, counts, overdueCounts int64
		)
		if err := rows.Scan(&currency, &receivables, &counts, &overdue, &overdueCounts); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire les créances: %w", err)
		}
		if c := currencies[currency]; c != nil {
			c.Receivables = receivables
			c.ReceivableCount = counts
			c.Overdue = overdue
			c.OverdueCount = overdueCounts
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calculer les créances: %w", err)
	}

	rows, err = s.Pool.Query(ctx, `
		SELECT currency, COALESCE(SUM(remaining_amount), 0)
		FROM advances
		WHERE remaining_amount > 0
		GROUP BY currency`)
	if err != nil {
		return nil, fmt.Errorf("calculer les avances: %w", err)
	}
	for rows.Next() {
		var (
			currency string
			amount   int64
		)
		if err := rows.Scan(&currency, &amount); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire les avances: %w", err)
		}
		if c := currencies[currency]; c != nil {
			c.Advances = amount
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calculer les avances: %w", err)
	}

	var clients, servicesToday, paymentsToday int64
	err = s.Pool.QueryRow(ctx, `
		SELECT
		    (SELECT COUNT(*) FROM clients),
		    (SELECT COUNT(*) FROM service_records WHERE status <> 'CANCELLED' AND created_at >= $1 AND created_at < $2),
		    (SELECT COUNT(*) FROM payments WHERE status = 'VALID' AND paid_at >= $1 AND paid_at < $2)`,
		start, end).Scan(&clients, &servicesToday, &paymentsToday)
	if err != nil {
		return nil, fmt.Errorf("compter les activités: %w", err)
	}

	return &Dashboard{
		Date:          start.Format("2006-01-02"),
		Currencies:    sortedTotals(currencies),
		Clients:       clients,
		ServicesToday: servicesToday,
		PaymentsToday: paymentsToday,
	}, nil
}

func (s *Service) Summary(ctx context.Context, from, to, groupBy string) (*Summary, error) {
	groupBy = strings.ToLower(strings.TrimSpace(groupBy))
	if groupBy == "" {
		groupBy = "day"
	}
	switch groupBy {
	case "day", "week", "month":
	default:
		return nil, &ValidationError{Message: "group_by doit être day, week ou month"}
	}

	start, end, err := s.dayBounds(from, to)
	if err != nil {
		return nil, err
	}

	periods := map[string]map[string]*CurrencyTotals{}
	getRow := func(period, currency string) *CurrencyTotals {
		p := periods[period]
		if p == nil {
			p = map[string]*CurrencyTotals{}
			periods[period] = p
		}
		c := p[currency]
		if c == nil {
			c = &CurrencyTotals{Currency: currency}
			p[currency] = c
		}
		return c
	}

	tz := s.Location.String()
	rows, err := s.Pool.Query(ctx, `
		SELECT to_char(date_trunc($3, COALESCE(delivered_at, created_at) AT TIME ZONE $4), 'YYYY-MM-DD'),
		       currency, COALESCE(SUM(total_amount), 0)
		FROM service_records
		WHERE status <> 'CANCELLED'
		  AND COALESCE(delivered_at, created_at) >= $1
		  AND COALESCE(delivered_at, created_at) < $2
		GROUP BY 1, currency`, start, end, groupBy, tz)
	if err != nil {
		return nil, fmt.Errorf("calculer le chiffre d'affaires: %w", err)
	}
	for rows.Next() {
		var (
			period, currency string
			revenue          int64
		)
		if err := rows.Scan(&period, &currency, &revenue); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire le chiffre d'affaires: %w", err)
		}
		getRow(period, currency).Revenue = revenue
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calculer le chiffre d'affaires: %w", err)
	}

	rows, err = s.Pool.Query(ctx, `
		SELECT to_char(date_trunc($3, ct.occurred_at AT TIME ZONE $4), 'YYYY-MM-DD'),
		       ca.currency,
		       COALESCE(SUM(ct.amount) FILTER (WHERE ct.source_type = 'PAYMENT' AND ct.direction = 'IN'), 0),
		       COALESCE(SUM(ct.amount) FILTER (WHERE ct.source_type = 'EXPENSE' AND ct.direction = 'OUT'), 0),
		       COALESCE(SUM(ct.amount) FILTER (WHERE ct.source_type = 'ADVANCE_REFUND' AND ct.direction = 'OUT'), 0),
		       COALESCE(SUM(CASE WHEN ct.direction = 'IN' THEN ct.amount ELSE -ct.amount END), 0)
		FROM cash_transactions ct
		JOIN cash_accounts ca ON ca.id = ct.cash_account_id
		WHERE ct.occurred_at >= $1 AND ct.occurred_at < $2
		GROUP BY 1, ca.currency`, start, end, groupBy, tz)
	if err != nil {
		return nil, fmt.Errorf("calculer les flux: %w", err)
	}
	for rows.Next() {
		var (
			period, currency             string
			receipts, expenses, refunds  int64
			net                          int64
		)
		if err := rows.Scan(&period, &currency, &receipts, &expenses, &refunds, &net); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire un flux: %w", err)
		}
		c := getRow(period, currency)
		c.Receipts = receipts
		c.Expenses = expenses
		c.AdvanceRefunds = refunds
		c.NetCashFlow = net
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calculer les flux: %w", err)
	}

	keys := make([]string, 0, len(periods))
	for k := range periods {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	list := make([]PeriodReport, 0, len(keys))
	for _, k := range keys {
		list = append(list, PeriodReport{Period: k, Currencies: sortedTotals(periods[k])})
	}

	return &Summary{
		From:    start.Format("2006-01-02"),
		To:      end.AddDate(0, 0, -1).Format("2006-01-02"),
		GroupBy: groupBy,
		Periods: list,
	}, nil
}

func sortedTotals(m map[string]*CurrencyTotals) []CurrencyTotals {
	list := make([]CurrencyTotals, 0, len(m))
	for _, c := range m {
		list = append(list, *c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Currency < list[j].Currency })
	return list
}
