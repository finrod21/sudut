package main

import (
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type MoneyTx struct {
	ID         int64   `json:"id"`
	TxDate     string  `json:"tx_date"` // YYYY-MM-DD
	Kind       string  `json:"kind"`    // income, expense
	Amount     float64 `json:"amount"`
	Currency   string  `json:"currency"`
	Category   string  `json:"category"`
	Account    string  `json:"account"`
	Note       string  `json:"note"`
	PersonID   *int64  `json:"person_id"`
	PersonName string  `json:"person_name,omitempty"`
	Tags       string  `json:"tags"`
	CreatedBy  string  `json:"created_by,omitempty"`
	CreatedAt  string  `json:"created_at"`
	UpdatedAt  string  `json:"updated_at"`
}

type CategoryTotal struct {
	Category string  `json:"category"`
	Amount   float64 `json:"amount"`
	Pct      float64 `json:"pct"`
}

type AccountTotal struct {
	Account string  `json:"account"`
	Balance float64 `json:"balance"`
	Income  float64 `json:"income"`
	Expense float64 `json:"expense"`
}

type MonthCashflow struct {
	Month   string  `json:"month"` // YYYY-MM
	Income  float64 `json:"income"`
	Expense float64 `json:"expense"`
	Net     float64 `json:"net"`
}

type MoneySummary struct {
	Month         string          `json:"month"`
	Currency      string          `json:"currency"`
	Income        float64         `json:"income"`
	Expense       float64         `json:"expense"`
	Net           float64         `json:"net"`
	MonthlyBudget float64         `json:"monthly_budget"`
	BudgetLeft    float64         `json:"budget_left"`
	TxCount       int             `json:"tx_count"`
	ByCategory    []CategoryTotal `json:"by_category"`
	Accounts      []AccountTotal  `json:"accounts"`
	History       []MonthCashflow `json:"history"`
}

func (s *Store) defaultCurrency() string {
	cur, _ := s.getSetting("currency")
	cur = strings.ToUpper(strings.TrimSpace(cur))
	if cur == "" {
		return "IDR"
	}
	return cur
}

func (s *Store) monthlyBudget() float64 {
	raw, _ := s.getSetting("monthly_budget")
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func (s *Store) listMoneyTx(month, kind, category, account, query string, limit int) ([]MoneyTx, error) {
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	var clauses []string
	var args []any
	if m := strings.TrimSpace(month); m != "" {
		clauses = append(clauses, "substr(t.tx_date, 1, 7) = ?")
		args = append(args, m)
	}
	if k := strings.ToLower(strings.TrimSpace(kind)); k == "income" || k == "expense" {
		clauses = append(clauses, "t.kind = ?")
		args = append(args, k)
	}
	if c := strings.TrimSpace(category); c != "" && strings.ToLower(c) != "all" {
		clauses = append(clauses, "LOWER(t.category) = LOWER(?)")
		args = append(args, c)
	}
	if a := strings.TrimSpace(account); a != "" && strings.ToLower(a) != "all" {
		clauses = append(clauses, "LOWER(t.account) = LOWER(?)")
		args = append(args, a)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(t.note LIKE ? OR t.category LIKE ? OR t.account LIKE ? OR t.tags LIKE ? OR COALESCE(p.name, '') LIKE ?)")
		args = append(args, like, like, like, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT t.id, t.tx_date, t.kind, t.amount, t.currency, t.category, t.account, t.note, t.person_id, COALESCE(p.name, ''), t.tags, t.created_by, t.created_at, t.updated_at
		FROM money_tx t
		LEFT JOIN people p ON p.id = t.person_id
		%s
		ORDER BY t.tx_date DESC, t.id DESC
		LIMIT ?`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []MoneyTx{}
	for rows.Next() {
		var tx MoneyTx
		var pid sql.NullInt64
		if err := rows.Scan(&tx.ID, &tx.TxDate, &tx.Kind, &tx.Amount, &tx.Currency, &tx.Category, &tx.Account, &tx.Note, &pid, &tx.PersonName, &tx.Tags, &tx.CreatedBy, &tx.CreatedAt, &tx.UpdatedAt); err != nil {
			return nil, err
		}
		if pid.Valid {
			v := pid.Int64
			tx.PersonID = &v
		}
		out = append(out, tx)
	}
	return out, rows.Err()
}

func (s *Store) createMoneyTx(tx MoneyTx) (MoneyTx, error) {
	now := nowISO()
	if tx.Kind != "income" {
		tx.Kind = "expense"
	}
	if strings.TrimSpace(tx.TxDate) == "" {
		tx.TxDate = todayStr()
	}
	if strings.TrimSpace(tx.Currency) == "" {
		tx.Currency = s.defaultCurrency()
	} else {
		tx.Currency = strings.ToUpper(strings.TrimSpace(tx.Currency))
	}
	if strings.TrimSpace(tx.Category) == "" {
		if tx.Kind == "income" {
			tx.Category = "Income"
		} else {
			tx.Category = "General"
		}
	}
	if strings.TrimSpace(tx.Account) == "" {
		tx.Account = "Cash"
	}
	res, err := s.db.Exec(
		`INSERT INTO money_tx (tx_date, kind, amount, currency, category, account, note, person_id, tags, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(tx.TxDate), tx.Kind, tx.Amount, tx.Currency,
		strings.TrimSpace(tx.Category), strings.TrimSpace(tx.Account), strings.TrimSpace(tx.Note),
		tx.PersonID, strings.TrimSpace(tx.Tags), strings.TrimSpace(tx.CreatedBy), now, now,
	)
	if err != nil {
		return tx, err
	}
	tx.ID, _ = res.LastInsertId()
	tx.CreatedAt = now
	tx.UpdatedAt = now
	return tx, nil
}

func (s *Store) updateMoneyTx(id int64, tx MoneyTx) (MoneyTx, error) {
	now := nowISO()
	if tx.Kind != "income" {
		tx.Kind = "expense"
	}
	if strings.TrimSpace(tx.TxDate) == "" {
		tx.TxDate = todayStr()
	}
	if strings.TrimSpace(tx.Currency) == "" {
		tx.Currency = s.defaultCurrency()
	} else {
		tx.Currency = strings.ToUpper(strings.TrimSpace(tx.Currency))
	}
	if strings.TrimSpace(tx.Category) == "" {
		tx.Category = "General"
	}
	if strings.TrimSpace(tx.Account) == "" {
		tx.Account = "Cash"
	}
	res, err := s.db.Exec(
		`UPDATE money_tx SET tx_date=?, kind=?, amount=?, currency=?, category=?, account=?, note=?, person_id=?, tags=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(tx.TxDate), tx.Kind, tx.Amount, tx.Currency,
		strings.TrimSpace(tx.Category), strings.TrimSpace(tx.Account), strings.TrimSpace(tx.Note),
		tx.PersonID, strings.TrimSpace(tx.Tags), now, id,
	)
	if err != nil {
		return tx, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return tx, sql.ErrNoRows
	}
	tx.ID = id
	tx.UpdatedAt = now
	return tx, nil
}

func (s *Store) deleteMoneyTx(id int64) error {
	_, err := s.db.Exec(`DELETE FROM money_tx WHERE id=?`, id)
	return err
}

func (s *Store) moneySummary(month, currency string) (MoneySummary, error) {
	if strings.TrimSpace(month) == "" {
		month = time.Now().Format("2006-01")
	}
	if strings.TrimSpace(currency) == "" {
		currency = s.defaultCurrency()
	} else {
		currency = strings.ToUpper(strings.TrimSpace(currency))
	}
	sum := MoneySummary{
		Month:         month,
		Currency:      currency,
		MonthlyBudget: s.monthlyBudget(),
		ByCategory:    []CategoryTotal{},
		Accounts:      []AccountTotal{},
		History:       []MonthCashflow{},
	}

	err := s.db.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN kind='income' THEN amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN kind='expense' THEN amount ELSE 0 END), 0),
			COUNT(*)
		FROM money_tx
		WHERE substr(tx_date, 1, 7) = ? AND UPPER(currency) = ?`, month, currency,
	).Scan(&sum.Income, &sum.Expense, &sum.TxCount)
	if err != nil {
		return sum, err
	}
	sum.Net = sum.Income - sum.Expense
	if sum.MonthlyBudget > 0 {
		sum.BudgetLeft = sum.MonthlyBudget - sum.Expense
	}

	// Expense breakdown by category for the month
	rows, err := s.db.Query(`
		SELECT category, SUM(amount) AS total
		FROM money_tx
		WHERE substr(tx_date, 1, 7) = ? AND UPPER(currency) = ? AND kind = 'expense'
		GROUP BY category
		ORDER BY total DESC`, month, currency)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var ct CategoryTotal
			if err := rows.Scan(&ct.Category, &ct.Amount); err == nil {
				if sum.Expense > 0 {
					ct.Pct = (ct.Amount / sum.Expense) * 100
				}
				sum.ByCategory = append(sum.ByCategory, ct)
			}
		}
	}

	// Running balance per account across all time (for selected currency)
	arows, err := s.db.Query(`
		SELECT account,
		       COALESCE(SUM(CASE WHEN kind='income' THEN amount ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN kind='expense' THEN amount ELSE 0 END), 0)
		FROM money_tx
		WHERE UPPER(currency) = ?
		GROUP BY account
		ORDER BY account ASC`, currency)
	if err == nil {
		defer arows.Close()
		for arows.Next() {
			var ac AccountTotal
			if err := arows.Scan(&ac.Account, &ac.Income, &ac.Expense); err == nil {
				ac.Balance = ac.Income - ac.Expense
				sum.Accounts = append(sum.Accounts, ac)
			}
		}
	}

	// 6-month history ending at selected month
	baseTime, err := time.Parse("2006-01", month)
	if err != nil {
		baseTime = time.Now()
	}
	histMap := map[string]MonthCashflow{}
	months := make([]string, 0, 6)
	for i := 5; i >= 0; i-- {
		m := baseTime.AddDate(0, -i, 0).Format("2006-01")
		months = append(months, m)
		histMap[m] = MonthCashflow{Month: m}
	}
	hrows, err := s.db.Query(`
		SELECT substr(tx_date, 1, 7) AS m,
		       COALESCE(SUM(CASE WHEN kind='income' THEN amount ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN kind='expense' THEN amount ELSE 0 END), 0)
		FROM money_tx
		WHERE UPPER(currency) = ? AND substr(tx_date, 1, 7) >= ? AND substr(tx_date, 1, 7) <= ?
		GROUP BY m`, currency, months[0], months[len(months)-1])
	if err == nil {
		defer hrows.Close()
		for hrows.Next() {
			var mc MonthCashflow
			if err := hrows.Scan(&mc.Month, &mc.Income, &mc.Expense); err == nil {
				mc.Net = mc.Income - mc.Expense
				histMap[mc.Month] = mc
			}
		}
	}
	for _, m := range months {
		sum.History = append(sum.History, histMap[m])
	}

	return sum, nil
}

func (s *Store) writeMoneyCSV(w io.Writer, month string) error {
	items, err := s.listMoneyTx(month, "", "", "", "", 1000)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"date", "kind", "amount", "currency", "category", "account", "person", "tags", "note"})
	for _, tx := range items {
		_ = cw.Write([]string{
			tx.TxDate, tx.Kind, strconv.FormatFloat(tx.Amount, 'f', -1, 64),
			tx.Currency, tx.Category, tx.Account, tx.PersonName, tx.Tags, tx.Note,
		})
	}
	cw.Flush()
	return cw.Error()
}
