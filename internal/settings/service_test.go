package settings

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newTestService() *Service {
	return &Service{Location: time.UTC}
}

func TestCreateExchangeRateRejectsInvalidValues(t *testing.T) {
	svc := newTestService()

	cases := []int64{0, -1, 2147483648}
	for _, value := range cases {
		if _, err := svc.CreateExchangeRate(context.Background(), value, "", "user"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("valeur %d: attendu ErrInvalidInput, obtenu %v", value, err)
		}
	}
}

func TestCreateExchangeRateRejectsInvalidDates(t *testing.T) {
	svc := newTestService()

	if _, err := svc.CreateExchangeRate(context.Background(), 2800, "13/12/2026", "user"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("date mal formée: attendu ErrInvalidInput, obtenu %v", err)
	}

	future := time.Now().In(time.UTC).AddDate(0, 0, 2).Format("2006-01-02")
	if _, err := svc.CreateExchangeRate(context.Background(), 2800, future, "user"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("date future: attendu ErrInvalidInput, obtenu %v", err)
	}
}

func TestUpdateBusinessSettingsValidation(t *testing.T) {
	svc := newTestService()

	invalid := []UpdateBusinessSettingsInput{
		{RegularDueDays: 0, BusinessDueDays: 10, BusinessCreditLimitUSDCents: 20000},
		{RegularDueDays: 4, BusinessDueDays: 0, BusinessCreditLimitUSDCents: 20000},
		{RegularDueDays: 4, BusinessDueDays: 10, BusinessCreditLimitUSDCents: -1},
	}

	for _, in := range invalid {
		if _, err := svc.UpdateBusinessSettings(context.Background(), in, "user"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%+v: attendu ErrInvalidInput, obtenu %v", in, err)
		}
	}
}

func TestCreateCashAccountValidation(t *testing.T) {
	svc := newTestService()

	cases := []CreateCashAccountInput{
		{Name: "", AccountType: "CASH", Currency: "USD"},
		{Name: "Caisse", AccountType: "CASH", Currency: "EUR"},
		{Name: "Caisse", AccountType: "SAFE", Currency: "USD"},
	}

	for _, in := range cases {
		if _, err := svc.CreateCashAccount(context.Background(), in, "user"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%+v: attendu ErrInvalidInput, obtenu %v", in, err)
		}
	}
}

func TestTodayUsesConfiguredLocation(t *testing.T) {
	svc := newTestService()
	if got := svc.Today(); got != time.Now().In(time.UTC).Format("2006-01-02") {
		t.Fatalf("Today() inattendu: %s", got)
	}
}
