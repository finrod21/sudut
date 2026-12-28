package main

import (
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Subscription struct {
	ID           int64   `json:"id"`
	Name         string  `json:"name"`
	Amount       float64 `json:"amount"`
	Currency     string  `json:"currency"`
	Cycle        string  `json:"cycle"` // daily, weekly, monthly, yearly
	NextDue      string  `json:"next_due"`
	Category     string  `json:"category"`
	Account      string  `json:"account"`
	AutoLogMoney bool    `json:"auto_log_money"`
	AutoDebet    bool    `json:"auto_debet"`
	Active       bool    `json:"active"`
	URL          string  `json:"url"`
	Notes        string  `json:"notes"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	DaysUntil    *int    `json:"days_until,omitempty"`
}

type BurnTotal struct {
	Currency string  `json:"currency"`
	Monthly  float64 `json:"monthly"`
	Yearly   float64 `json:"yearly"`
	Count    int     `json:"count"`
}

var autoDebetMu sync.Mutex

func normalizeCycle(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "daily", "weekly", "monthly", "yearly":
		return strings.ToLower(strings.TrimSpace(c))
	default:
		return "monthly"
	}
}

func advanceCycleDate(cur, cycle string) string {
	base := time.Now()
	if cur != "" {
		if t, err := time.Parse("2006-01-02", cur); err == nil {
			base = t
		}
	}
	switch normalizeCycle(cycle) {
	case "daily":
		return base.AddDate(0, 0, 1).Format("2006-01-02")
	case "weekly":
		return base.AddDate(0, 0, 7).Format("2006-01-02")
	case "yearly":
		return base.AddDate(1, 0, 0).Format("2006-01-02")
	default:
		return base.AddDate(0, 1, 0).Format("2006-01-02")
	}
}

func enrichSub(sub *Subscription) {
	if sub.NextDue == "" {
		return
	}
	t, err := time.Parse("2006-01-02", sub.NextDue)
	if err != nil {
		return
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	target := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location())
	d := int(target.Sub(today).Hours() / 24)
	sub.DaysUntil = &d
}

func (s *Store) listSubscriptions(includeInactive bool) ([]Subscription, error) {
	where := "WHERE active = 1"
	if includeInactive {
		where = ""
	}
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT id, name, amount, currency, cycle, next_due, category, account, auto_log_money, auto_debet, active, url, notes, created_at, updated_at
		FROM subscriptions %s
		ORDER BY active DESC, CASE WHEN next_due = '' THEN 1 ELSE 0 END ASC, next_due ASC, LOWER(name) ASC`, where))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		var sub Subscription
		var autoLog, autoDebet, active int
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.Amount, &sub.Currency, &sub.Cycle, &sub.NextDue, &sub.Category, &sub.Account, &autoLog, &autoDebet, &active, &sub.URL, &sub.Notes, &sub.CreatedAt, &sub.UpdatedAt); err != nil {
			return nil, err
		}
		sub.AutoLogMoney = autoLog != 0
		sub.AutoDebet = autoDebet != 0
		sub.Active = active != 0
		enrichSub(&sub)
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *Store) getSubscription(id int64) (Subscription, error) {
	var sub Subscription
	var autoLog, autoDebet, active int
	err := s.db.QueryRow(`
		SELECT id, name, amount, currency, cycle, next_due, category, account, auto_log_money, auto_debet, active, url, notes, created_at, updated_at
		FROM subscriptions WHERE id = ?`, id).
		Scan(&sub.ID, &sub.Name, &sub.Amount, &sub.Currency, &sub.Cycle, &sub.NextDue, &sub.Category, &sub.Account, &autoLog, &autoDebet, &active, &sub.URL, &sub.Notes, &sub.CreatedAt, &sub.UpdatedAt)
	sub.AutoLogMoney = autoLog != 0
	sub.AutoDebet = autoDebet != 0
	sub.Active = active != 0
	if err == nil {
		enrichSub(&sub)
	}
	return sub, err
}

func (s *Store) createSubscription(sub Subscription) (Subscription, error) {
	now := nowISO()
	sub.Cycle = normalizeCycle(sub.Cycle)
	if strings.TrimSpace(sub.Currency) == "" {
		sub.Currency = s.defaultCurrency()
	} else {
		sub.Currency = strings.ToUpper(strings.TrimSpace(sub.Currency))
	}
	if strings.TrimSpace(sub.Category) == "" {
		sub.Category = "Bills"
	}
	if strings.TrimSpace(sub.Account) == "" {
		sub.Account = "Bank"
	}
	if strings.TrimSpace(sub.NextDue) == "" {
		sub.NextDue = todayStr()
	}
	if sub.AutoDebet {
		sub.AutoLogMoney = true
	}
	res, err := s.db.Exec(
		`INSERT INTO subscriptions (name, amount, currency, cycle, next_due, category, account, auto_log_money, auto_debet, active, url, notes, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(sub.Name), sub.Amount, sub.Currency, sub.Cycle, strings.TrimSpace(sub.NextDue),
		strings.TrimSpace(sub.Category), strings.TrimSpace(sub.Account), boolInt(sub.AutoLogMoney), boolInt(sub.AutoDebet), boolInt(sub.Active),
		strings.TrimSpace(sub.URL), strings.TrimSpace(sub.Notes), now, now,
	)
	if err != nil {
		return sub, err
	}
	sub.ID, _ = res.LastInsertId()
	sub.CreatedAt = now
	sub.UpdatedAt = now
	enrichSub(&sub)
	return sub, nil
}

func (s *Store) updateSubscription(id int64, sub Subscription) (Subscription, error) {
	now := nowISO()
	sub.Cycle = normalizeCycle(sub.Cycle)
	if strings.TrimSpace(sub.Currency) == "" {
		sub.Currency = s.defaultCurrency()
	} else {
		sub.Currency = strings.ToUpper(strings.TrimSpace(sub.Currency))
	}
	if strings.TrimSpace(sub.Category) == "" {
		sub.Category = "Bills"
	}
	if strings.TrimSpace(sub.Account) == "" {
		sub.Account = "Bank"
	}
	if sub.AutoDebet {
		sub.AutoLogMoney = true
	}
	res, err := s.db.Exec(
		`UPDATE subscriptions SET name=?, amount=?, currency=?, cycle=?, next_due=?, category=?, account=?, auto_log_money=?, auto_debet=?, active=?, url=?, notes=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(sub.Name), sub.Amount, sub.Currency, sub.Cycle, strings.TrimSpace(sub.NextDue),
		strings.TrimSpace(sub.Category), strings.TrimSpace(sub.Account), boolInt(sub.AutoLogMoney), boolInt(sub.AutoDebet), boolInt(sub.Active),
		strings.TrimSpace(sub.URL), strings.TrimSpace(sub.Notes), now, id,
	)
	if err != nil {
		return sub, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sub, sql.ErrNoRows
	}
	sub.ID = id
	sub.UpdatedAt = now
	enrichSub(&sub)
	return sub, nil
}

func (s *Store) deleteSubscription(id int64) error {
	_, err := s.db.Exec(`DELETE FROM subscriptions WHERE id = ?`, id)
	return err
}

func (s *Store) paySubscription(id int64, logMoney bool) (Subscription, *MoneyTx, error) {
	sub, err := s.getSubscription(id)
	if err != nil {
		return sub, nil, err
	}
	var logged *MoneyTx
	if logMoney || sub.AutoLogMoney {
		tx, err := s.createMoneyTx(MoneyTx{
			TxDate:   todayStr(),
			Kind:     "expense",
			Amount:   sub.Amount,
			Currency: sub.Currency,
			Category: sub.Category,
			Account:  sub.Account,
			Note:     sub.Name + " (" + sub.Cycle + ")",
			Tags:     "subscription",
		})
		if err != nil {
			return sub, nil, err
		}
		logged = &tx
	}
	sub.NextDue = advanceCycleDate(sub.NextDue, sub.Cycle)
	updated, err := s.updateSubscription(id, sub)
	return updated, logged, err
}

// processAutoDebets automatically debits due subscriptions with auto_debet=1 up to today.
func (s *Store) processAutoDebets() int {
	autoDebetMu.Lock()
	defer autoDebetMu.Unlock()

	subs, err := s.listSubscriptions(false)
	if err != nil {
		return 0
	}
	today := todayStr()
	count := 0
	for _, sub := range subs {
		if !sub.Active || !sub.AutoDebet || sub.NextDue == "" {
			continue
		}
		cur := sub.NextDue
		for step := 0; step < 31 && cur <= today; step++ {
			if _, err := s.createMoneyTx(MoneyTx{
				TxDate:   cur,
				Kind:     "expense",
				Amount:   sub.Amount,
				Currency: sub.Currency,
				Category: sub.Category,
				Account:  sub.Account,
				Note:     sub.Name + " (auto-debet " + sub.Cycle + ")",
				Tags:     "auto-debet," + sub.Cycle,
			}); err != nil {
				break
			}
			count++
			next := advanceCycleDate(cur, sub.Cycle)
			if next <= cur {
				break
			}
			cur = next
		}
		if cur != sub.NextDue {
			sub.NextDue = cur
			_, _ = s.updateSubscription(sub.ID, sub)
		}
	}
	return count
}

func (s *Store) subscriptionBurn() []BurnTotal {
	subs, err := s.listSubscriptions(false)
	if err != nil {
		return []BurnTotal{}
	}
	m := map[string]*BurnTotal{}
	for _, sub := range subs {
		bt, ok := m[sub.Currency]
		if !ok {
			bt = &BurnTotal{Currency: sub.Currency}
			m[sub.Currency] = bt
		}
		bt.Count++
		switch sub.Cycle {
		case "daily":
			bt.Monthly += sub.Amount * 30.0
			bt.Yearly += sub.Amount * 365.0
		case "weekly":
			bt.Monthly += sub.Amount * 52.0 / 12.0
			bt.Yearly += sub.Amount * 52.0
		case "yearly":
			bt.Monthly += sub.Amount / 12.0
			bt.Yearly += sub.Amount
		default:
			bt.Monthly += sub.Amount
			bt.Yearly += sub.Amount * 12.0
		}
	}
	out := make([]BurnTotal, 0, len(m))
	for _, bt := range m {
		out = append(out, *bt)
	}
	return out
}

// Quick Indonesian Natural Expense/Auto-Debet Parser
// Examples: "pengeluaran indomart 20ribu", "parkir 5000", "pengeluaran transport 25000",
// "pengeluaran harian kopi 15rb", "gaji 5jt via bca"

type QuickParseResult struct {
	Kind      string  `json:"kind"` // expense, income
	Amount    float64 `json:"amount"`
	Category  string  `json:"category"`
	Account   string  `json:"account"`
	Note      string  `json:"note"`
	AutoDebet bool    `json:"auto_debet"`
	Cycle     string  `json:"cycle"` // "", daily, weekly, monthly
}

var (
	reQuickAmt = regexp.MustCompile(`(?i)\b(?:rp\.?\s*)?(\d+(?:[.,]\d{3})*(?:[.,]\d{1,2})?)\s*(ribu|rb|k|juta|jt|m)?\b`)
	reAcctWord = regexp.MustCompile(`(?i)\b(?:via|pakai|pake|dari|ke)\s+(gopay|shopeepay|jago|bca|ovo|dana|mandiri|bri|qris|cash|bank|tunai)\b`)
)

func parseQuickExpenseText(raw, defaultAccount string) (QuickParseResult, error) {
	txt := strings.TrimSpace(raw)
	if txt == "" {
		return QuickParseResult{}, fmt.Errorf("empty text")
	}
	low := strings.ToLower(txt)
	res := QuickParseResult{
		Kind:    "expense",
		Account: defaultAccount,
	}
	if res.Account == "" {
		res.Account = "Cash"
	}

	if hasAny(low, "pemasukan", "income", "gaji", "bonus", "masuk", "terima") {
		res.Kind = "income"
	}

	if hasAny(low, "harian", "tiap hari", "setiap hari", "daily", "autodebet", "auto debet", "auto-debet") {
		res.AutoDebet = true
		res.Cycle = "daily"
	} else if hasAny(low, "mingguan", "tiap minggu", "weekly") {
		res.AutoDebet = true
		res.Cycle = "weekly"
	} else if hasAny(low, "bulanan", "tiap bulan", "monthly") {
		res.AutoDebet = true
		res.Cycle = "monthly"
	}

	if m := reAcctWord.FindStringSubmatch(txt); len(m) > 1 {
		res.Account = normalizeAcctName(m[1])
		txt = strings.TrimSpace(strings.Replace(txt, m[0], " ", 1))
	} else {
		for _, ak := range []string{"shopeepay", "gopay", "jago", "bca", "ovo", "dana", "mandiri", "bri", "qris"} {
			if regexp.MustCompile(`(?i)\b` + ak + `\b`).MatchString(low) {
				res.Account = normalizeAcctName(ak)
				break
			}
		}
	}

	// Extract amount (prefer match with suffix or last valid numeric token)
	matches := reQuickAmt.FindAllStringSubmatchIndex(txt, -1)
	if len(matches) == 0 {
		return res, fmt.Errorf("could not find amount in %q", raw)
	}
	chosenIdx := len(matches) - 1
	for i, idx := range matches {
		if idx[4] != -1 { // has unit suffix (ribu/rb/k/jt/juta)
			chosenIdx = i
			break
		}
	}
	mIdx := matches[chosenIdx]
	numRaw := txt[mIdx[2]:mIdx[3]]
	unit := ""
	if mIdx[4] != -1 {
		unit = strings.ToLower(txt[mIdx[4]:mIdx[5]])
	}
	val := parseQuickNumber(numRaw, unit)
	if val <= 0 {
		return res, fmt.Errorf("invalid amount %q", numRaw+unit)
	}
	res.Amount = val

	// Clean note text
	cleaned := strings.TrimSpace(txt[:mIdx[0]] + " " + txt[mIdx[1]:])
	for _, filler := range []string{
		"pengeluaran", "pemasukan", "autodebet", "auto debet", "auto-debet",
		"harian", "tiap hari", "setiap hari", "mingguan", "tiap minggu",
		"bulanan", "tiap bulan", "daily", "weekly", "monthly",
		"bayar", "beli", "untuk", "buat", "rp",
	} {
		reF := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(filler) + `\b`)
		cleaned = reF.ReplaceAllString(cleaned, " ")
	}
	cleaned = strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(cleaned, " "))
	if cleaned == "" {
		if res.Kind == "income" {
			cleaned = "Income"
		} else {
			cleaned = "Expense"
		}
	} else {
		cleaned = strings.ToUpper(cleaned[:1]) + cleaned[1:]
	}
	res.Note = cleaned
	res.Category = guessQuickCategory(low, res.Kind)
	return res, nil
}

func parseQuickNumber(numRaw, unit string) float64 {
	if unit == "" {
		// Standard IDR thousand-dot format like 20.000 or 25000
		clean := strings.ReplaceAll(numRaw, ".", "")
		clean = strings.ReplaceAll(clean, ",", "")
		v, _ := strconv.ParseFloat(clean, 64)
		return v
	}
	// With suffix like 1.5jt or 20rb or 2,5jt
	clean := strings.ReplaceAll(numRaw, ",", ".")
	if strings.Count(clean, ".") > 1 {
		clean = strings.ReplaceAll(clean, ".", "")
	}
	v, _ := strconv.ParseFloat(clean, 64)
	switch unit {
	case "ribu", "rb", "k":
		return v * 1000
	case "juta", "jt", "m":
		return v * 1_000_000
	default:
		return v
	}
}

func normalizeAcctName(s string) string {
	switch strings.ToLower(s) {
	case "gopay":
		return "GoPay"
	case "shopeepay":
		return "ShopeePay"
	case "jago":
		return "Jago"
	case "bca":
		return "BCA"
	case "ovo":
		return "OVO"
	case "dana":
		return "DANA"
	case "mandiri":
		return "Mandiri"
	case "bri":
		return "BRI"
	case "qris":
		return "QRIS"
	case "bank":
		return "Bank"
	default:
		return "Cash"
	}
}

func hasAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func guessQuickCategory(low, kind string) string {
	if kind == "income" {
		return "Salary"
	}
	switch {
	case hasAny(low, "indomaret", "indomart", "idm", "alfamart", "alfamidi", "belanja", "superindo"):
		return "Groceries"
	case hasAny(low, "parkir", "bensin", "pertamina", "shell", "transport", "gojek", "grab", "ojol", "tol", "kereta", "krl", "mrt", "bus"):
		return "Transport"
	case hasAny(low, "makan", "jajan", "kopi", "coffee", "seblak", "bakso", "mie", "ayam", "nasi", "minum", "cafe", "resto", "warung", "gofood", "grabfood"):
		return "Food"
	case hasAny(low, "listrik", "pln", "pdam", "pulsa", "kuota", "internet", "wifi", "telkomsel", "netflix", "spotify", "tagihan", "bill"):
		return "Bills"
	case hasAny(low, "transfer", "kirim"):
		return "Transfer"
	case hasAny(low, "obat", "apotek", "dokter", "klinik", "sehat"):
		return "Health"
	default:
		return "General"
	}
}
