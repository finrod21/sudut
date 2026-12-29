package main

import (
	"database/sql"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"
)

var avatarPalette = []string{
	"#58a6ff", "#3fb950", "#d29922", "#f778ba",
	"#a371f7", "#39c5cf", "#ffa657", "#ff7b72",
}

func pickAvatarColor(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(name))))
	return avatarPalette[int(h.Sum32())%len(avatarPalette)]
}

type Person struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Nickname       string `json:"nickname"`
	Relation       string `json:"relation"`
	Contact        string `json:"contact"`
	Company        string `json:"company"`
	Role           string `json:"role"`
	Location       string `json:"location"`
	HowMet         string `json:"how_met"`
	Birthday       string `json:"birthday"`
	Tags           string `json:"tags"`
	Likes          string `json:"likes"`
	Dislikes       string `json:"dislikes"`
	Allergies      string `json:"allergies"`
	Notes          string `json:"notes"`
	LastTalked     string `json:"last_talked"`
	TouchEveryDays int    `json:"touch_every_days"`
	AvatarColor    string `json:"avatar_color"`
	AvatarFileID   *int64 `json:"avatar_file_id"`
	Pinned         bool   `json:"pinned"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
	// Computed fields
	CatchupOverdue bool   `json:"catchup_overdue"`
	DaysSinceTalk  *int   `json:"days_since_talk,omitempty"`
	ChatRoomID     *int64 `json:"chat_room_id,omitempty"`
	IsPeer         bool   `json:"is_peer,omitempty"`
}

type PersonContact struct {
	ID        int64  `json:"id"`
	PersonID  int64  `json:"person_id"`
	Label     string `json:"label"`
	Value     string `json:"value"`
	CreatedAt string `json:"created_at"`
}

type Relationship struct {
	ID          int64  `json:"id"`
	PersonID    int64  `json:"person_id"`
	RelatedID   int64  `json:"related_id"`
	RelatedName string `json:"related_name"`
	Kind        string `json:"kind"`
	Notes       string `json:"notes"`
	CreatedAt   string `json:"created_at"`
}

type Interaction struct {
	ID         int64  `json:"id"`
	PersonID   int64  `json:"person_id"`
	PersonName string `json:"person_name,omitempty"`
	Kind       string `json:"kind"` // met, call, video, chat, email, note, gift, other
	HappenedOn string `json:"happened_on"`
	Mood       string `json:"mood"`
	Summary    string `json:"summary"`
	CreatedAt  string `json:"created_at"`
}

type Gift struct {
	ID         int64   `json:"id"`
	PersonID   int64   `json:"person_id"`
	PersonName string  `json:"person_name,omitempty"`
	Name       string  `json:"name"`
	Status     string  `json:"status"` // idea, planned, given
	Price      float64 `json:"price"`
	Currency   string  `json:"currency"`
	URL        string  `json:"url"`
	Notes      string  `json:"notes"`
	CreatedAt  string  `json:"created_at"`
	UpdatedAt  string  `json:"updated_at"`
}

type Debt struct {
	ID         int64   `json:"id"`
	PersonID   int64   `json:"person_id"`
	PersonName string  `json:"person_name,omitempty"`
	Direction  string  `json:"direction"` // lent (they owe me), owed (I owe them)
	Amount     float64 `json:"amount"`
	Currency   string  `json:"currency"`
	Reason     string  `json:"reason"`
	HappenedOn string  `json:"happened_on"`
	Settled    bool    `json:"settled"`
	SettledAt  string  `json:"settled_at"`
	CreatedAt  string  `json:"created_at"`
}

type DebtSummary struct {
	Currency string  `json:"currency"`
	Lent     float64 `json:"lent"`
	Owed     float64 `json:"owed"`
	Net      float64 `json:"net"`
}

type ImportantDate struct {
	ID         int64  `json:"id"`
	PersonID   int64  `json:"person_id"`
	PersonName string `json:"person_name,omitempty"`
	Label      string `json:"label"`
	DateValue  string `json:"date_value"` // YYYY-MM-DD or MM-DD
	Recurring  bool   `json:"recurring"`
	Notes      string `json:"notes"`
	CreatedAt  string `json:"created_at"`
}

type UpcomingEvent struct {
	PersonID int64  `json:"person_id"`
	Name     string `json:"name"`
	Relation string `json:"relation"`
	Label    string `json:"label"`
	DateStr  string `json:"date"`
	DaysAway int    `json:"days_away"`
	Kind     string `json:"kind"` // birthday or date
}

func enrichPerson(p *Person) {
	if p.AvatarColor == "" {
		p.AvatarColor = pickAvatarColor(p.Name)
	}
	if p.LastTalked == "" {
		if p.TouchEveryDays > 0 {
			p.CatchupOverdue = true
		}
		return
	}
	t, err := time.Parse("2006-01-02", p.LastTalked)
	if err != nil {
		return
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	target := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location())
	days := int(today.Sub(target).Hours() / 24)
	if days < 0 {
		days = 0
	}
	p.DaysSinceTalk = &days
	if p.TouchEveryDays > 0 && days >= p.TouchEveryDays {
		p.CatchupOverdue = true
	}
}

const personSelectCols = `
	id, name, nickname, relation, contact, company, role, location, how_met,
	birthday, tags, likes, dislikes, allergies, notes, last_talked,
	touch_every_days, avatar_color, avatar_file_id, pinned, created_at, updated_at`

func scanPerson(scanner interface{ Scan(...any) error }) (Person, error) {
	var p Person
	var pinned int
	var afid sql.NullInt64
	err := scanner.Scan(
		&p.ID, &p.Name, &p.Nickname, &p.Relation, &p.Contact, &p.Company, &p.Role,
		&p.Location, &p.HowMet, &p.Birthday, &p.Tags, &p.Likes, &p.Dislikes,
		&p.Allergies, &p.Notes, &p.LastTalked, &p.TouchEveryDays, &p.AvatarColor,
		&afid, &pinned, &p.CreatedAt, &p.UpdatedAt,
	)
	if afid.Valid {
		v := afid.Int64
		p.AvatarFileID = &v
	}
	p.Pinned = pinned != 0
	if err == nil {
		enrichPerson(&p)
	}
	return p, err
}

func (s *Store) listPeople(query, relation string) ([]Person, error) {
	var clauses []string
	var args []any
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, `(name LIKE ? OR nickname LIKE ? OR relation LIKE ? OR contact LIKE ? OR company LIKE ? OR role LIKE ? OR location LIKE ? OR tags LIKE ? OR likes LIKE ? OR dislikes LIKE ? OR notes LIKE ?)`)
		for i := 0; i < 11; i++ {
			args = append(args, like)
		}
	}
	rel := strings.ToLower(strings.TrimSpace(relation))
	if rel != "" && rel != "all" && rel != "overdue" {
		clauses = append(clauses, "LOWER(relation) = ?")
		args = append(args, rel)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	rows, err := s.db.Query(fmt.Sprintf(`SELECT %s FROM people %s ORDER BY pinned DESC, LOWER(name) ASC`, personSelectCols, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Person{}
	for rows.Next() {
		p, err := scanPerson(rows)
		if err != nil {
			return nil, err
		}
		if rel == "overdue" && !p.CatchupOverdue {
			continue
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.attachPersonChatRooms(out)
	return out, nil
}

func (s *Store) attachPersonChatRooms(people []Person) {
	if len(people) == 0 {
		return
	}
	peerRooms := map[int64]int64{}
	if rows, err := s.db.Query(`SELECT person_id, room_id FROM peer_nodes WHERE person_id IS NOT NULL AND room_id IS NOT NULL AND status = 'active' ORDER BY id DESC`); err == nil {
		for rows.Next() {
			var pid, rid int64
			if err := rows.Scan(&pid, &rid); err == nil {
				if _, exists := peerRooms[pid]; !exists {
					peerRooms[pid] = rid
				}
			}
		}
		rows.Close()
	}
	shareRooms := map[int64]int64{}
	if rows, err := s.db.Query(`SELECT person_id, room_id FROM chat_shares WHERE person_id IS NOT NULL AND room_id IS NOT NULL ORDER BY id DESC`); err == nil {
		for rows.Next() {
			var pid, rid int64
			if err := rows.Scan(&pid, &rid); err == nil {
				if _, exists := shareRooms[pid]; !exists {
					shareRooms[pid] = rid
				}
			}
		}
		rows.Close()
	}
	dmByName := map[string]int64{}
	if rows, err := s.db.Query(`SELECT id, name FROM chat_rooms ORDER BY id DESC`); err == nil {
		for rows.Next() {
			var rid int64
			var name string
			if err := rows.Scan(&rid, &name); err == nil {
				low := strings.ToLower(strings.TrimSpace(name))
				if strings.HasPrefix(low, "dm:") {
					key := strings.TrimSpace(strings.TrimPrefix(low, "dm:"))
					if _, exists := dmByName[key]; !exists {
						dmByName[key] = rid
					}
				}
			}
		}
		rows.Close()
	}
	for i := range people {
		pid := people[i].ID
		if rid, ok := peerRooms[pid]; ok {
			v := rid
			people[i].ChatRoomID = &v
			people[i].IsPeer = true
		} else if rid, ok := shareRooms[pid]; ok {
			v := rid
			people[i].ChatRoomID = &v
		} else if rid, ok := dmByName[strings.ToLower(strings.TrimSpace(people[i].Name))]; ok {
			v := rid
			people[i].ChatRoomID = &v
		}
	}
}

func (s *Store) getPerson(id int64) (Person, error) {
	row := s.db.QueryRow(fmt.Sprintf(`SELECT %s FROM people WHERE id = ?`, personSelectCols), id)
	p, err := scanPerson(row)
	if err == nil {
		slice := []Person{p}
		s.attachPersonChatRooms(slice)
		p = slice[0]
	}
	return p, err
}

func (s *Store) createPerson(p Person) (Person, error) {
	now := nowISO()
	if strings.TrimSpace(p.Relation) == "" {
		p.Relation = "friend"
	}
	if strings.TrimSpace(p.AvatarColor) == "" {
		p.AvatarColor = pickAvatarColor(p.Name)
	}
	res, err := s.db.Exec(`
		INSERT INTO people (
			name, nickname, relation, contact, company, role, location, how_met,
			birthday, tags, likes, dislikes, allergies, notes, last_talked,
			touch_every_days, avatar_color, avatar_file_id, pinned, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(p.Name), strings.TrimSpace(p.Nickname), strings.TrimSpace(p.Relation),
		strings.TrimSpace(p.Contact), strings.TrimSpace(p.Company), strings.TrimSpace(p.Role),
		strings.TrimSpace(p.Location), strings.TrimSpace(p.HowMet), strings.TrimSpace(p.Birthday),
		strings.TrimSpace(p.Tags), strings.TrimSpace(p.Likes), strings.TrimSpace(p.Dislikes),
		strings.TrimSpace(p.Allergies), p.Notes, strings.TrimSpace(p.LastTalked),
		p.TouchEveryDays, strings.TrimSpace(p.AvatarColor), p.AvatarFileID, boolInt(p.Pinned), now, now,
	)
	if err != nil {
		return p, err
	}
	p.ID, _ = res.LastInsertId()
	p.CreatedAt = now
	p.UpdatedAt = now
	enrichPerson(&p)
	return p, nil
}

func (s *Store) updatePerson(id int64, p Person) (Person, error) {
	now := nowISO()
	if strings.TrimSpace(p.Relation) == "" {
		p.Relation = "friend"
	}
	if strings.TrimSpace(p.AvatarColor) == "" {
		p.AvatarColor = pickAvatarColor(p.Name)
	}
	res, err := s.db.Exec(`
		UPDATE people SET
			name=?, nickname=?, relation=?, contact=?, company=?, role=?, location=?, how_met=?,
			birthday=?, tags=?, likes=?, dislikes=?, allergies=?, notes=?, last_talked=?,
			touch_every_days=?, avatar_color=?, avatar_file_id=?, pinned=?, updated_at=?
		WHERE id=?`,
		strings.TrimSpace(p.Name), strings.TrimSpace(p.Nickname), strings.TrimSpace(p.Relation),
		strings.TrimSpace(p.Contact), strings.TrimSpace(p.Company), strings.TrimSpace(p.Role),
		strings.TrimSpace(p.Location), strings.TrimSpace(p.HowMet), strings.TrimSpace(p.Birthday),
		strings.TrimSpace(p.Tags), strings.TrimSpace(p.Likes), strings.TrimSpace(p.Dislikes),
		strings.TrimSpace(p.Allergies), p.Notes, strings.TrimSpace(p.LastTalked),
		p.TouchEveryDays, strings.TrimSpace(p.AvatarColor), p.AvatarFileID, boolInt(p.Pinned), now, id,
	)
	if err != nil {
		return p, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return p, sql.ErrNoRows
	}
	p.ID = id
	p.UpdatedAt = now
	enrichPerson(&p)
	return p, nil
}

func (s *Store) deletePerson(id int64) error {
	_, err := s.db.Exec(`DELETE FROM people WHERE id = ?`, id)
	return err
}

func (s *Store) overdueCatchups() ([]Person, error) {
	return s.listPeople("", "overdue")
}

// Person contacts (extra handles/phones/emails)

func (s *Store) listPersonContacts(personID int64) ([]PersonContact, error) {
	rows, err := s.db.Query(
		`SELECT id, person_id, label, value, created_at FROM person_contacts WHERE person_id=? ORDER BY id ASC`,
		personID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonContact{}
	for rows.Next() {
		var pc PersonContact
		if err := rows.Scan(&pc.ID, &pc.PersonID, &pc.Label, &pc.Value, &pc.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, pc)
	}
	return out, rows.Err()
}

func (s *Store) addPersonContact(pc PersonContact) (PersonContact, error) {
	now := nowISO()
	if strings.TrimSpace(pc.Label) == "" {
		pc.Label = "phone"
	}
	res, err := s.db.Exec(
		`INSERT INTO person_contacts (person_id, label, value, created_at) VALUES (?, ?, ?, ?)`,
		pc.PersonID, strings.TrimSpace(pc.Label), strings.TrimSpace(pc.Value), now,
	)
	if err != nil {
		return pc, err
	}
	pc.ID, _ = res.LastInsertId()
	pc.CreatedAt = now
	return pc, nil
}

func (s *Store) deletePersonContact(id int64) error {
	_, err := s.db.Exec(`DELETE FROM person_contacts WHERE id=?`, id)
	return err
}

// Relationships (shown bidirectionally!)

func (s *Store) listRelationships(personID int64) ([]Relationship, error) {
	rows, err := s.db.Query(`
		SELECT r.id, r.person_id, r.related_id, p.name, r.kind, r.notes, r.created_at
		FROM relationships r
		JOIN people p ON p.id = r.related_id
		WHERE r.person_id = ?
		UNION ALL
		SELECT r.id, r.related_id, r.person_id, p.name, r.kind, r.notes, r.created_at
		FROM relationships r
		JOIN people p ON p.id = r.person_id
		WHERE r.related_id = ?
		ORDER BY 4 ASC`, personID, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Relationship{}
	for rows.Next() {
		var r Relationship
		if err := rows.Scan(&r.ID, &r.PersonID, &r.RelatedID, &r.RelatedName, &r.Kind, &r.Notes, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) addRelationship(r Relationship) (Relationship, error) {
	if r.PersonID == r.RelatedID {
		return r, fmt.Errorf("cannot link a person to themselves")
	}
	now := nowISO()
	if strings.TrimSpace(r.Kind) == "" {
		r.Kind = "friend"
	}
	res, err := s.db.Exec(
		`INSERT INTO relationships (person_id, related_id, kind, notes, created_at) VALUES (?, ?, ?, ?, ?)`,
		r.PersonID, r.RelatedID, strings.TrimSpace(r.Kind), strings.TrimSpace(r.Notes), now,
	)
	if err != nil {
		return r, err
	}
	r.ID, _ = res.LastInsertId()
	r.CreatedAt = now
	return r, nil
}

func (s *Store) deleteRelationship(id int64) error {
	_, err := s.db.Exec(`DELETE FROM relationships WHERE id=?`, id)
	return err
}

// Interactions

func (s *Store) listInteractions(personID int64, limit int) ([]Interaction, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var rows *sql.Rows
	var err error
	if personID > 0 {
		rows, err = s.db.Query(`
			SELECT i.id, i.person_id, p.name, i.kind, i.happened_on, i.mood, i.summary, i.created_at
			FROM interactions i
			JOIN people p ON p.id = i.person_id
			WHERE i.person_id = ?
			ORDER BY i.happened_on DESC, i.id DESC
			LIMIT ?`, personID, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT i.id, i.person_id, p.name, i.kind, i.happened_on, i.mood, i.summary, i.created_at
			FROM interactions i
			JOIN people p ON p.id = i.person_id
			ORDER BY i.happened_on DESC, i.id DESC
			LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Interaction{}
	for rows.Next() {
		var it Interaction
		if err := rows.Scan(&it.ID, &it.PersonID, &it.PersonName, &it.Kind, &it.HappenedOn, &it.Mood, &it.Summary, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) addInteraction(it Interaction) (Interaction, error) {
	now := nowISO()
	if strings.TrimSpace(it.Kind) == "" {
		it.Kind = "chat"
	}
	if strings.TrimSpace(it.HappenedOn) == "" {
		it.HappenedOn = todayStr()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return it, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(
		`INSERT INTO interactions (person_id, kind, happened_on, mood, summary, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		it.PersonID, strings.TrimSpace(it.Kind), strings.TrimSpace(it.HappenedOn), strings.TrimSpace(it.Mood), strings.TrimSpace(it.Summary), now,
	)
	if err != nil {
		return it, err
	}
	it.ID, _ = res.LastInsertId()
	it.CreatedAt = now

	if it.Kind != "note" && it.Kind != "money" {
		if _, err := tx.Exec(
			`UPDATE people SET last_talked = CASE WHEN last_talked = '' OR ? > last_talked THEN ? ELSE last_talked END, updated_at = ? WHERE id = ?`,
			it.HappenedOn, it.HappenedOn, now, it.PersonID,
		); err != nil {
			return it, err
		}
	}
	if err := tx.Commit(); err != nil {
		return it, err
	}
	return it, nil
}

func (s *Store) updateInteraction(id int64, it Interaction) (Interaction, error) {
	if strings.TrimSpace(it.Kind) == "" {
		it.Kind = "chat"
	}
	if strings.TrimSpace(it.HappenedOn) == "" {
		it.HappenedOn = todayStr()
	}
	res, err := s.db.Exec(
		`UPDATE interactions SET kind=?, happened_on=?, mood=?, summary=? WHERE id=?`,
		strings.TrimSpace(it.Kind), strings.TrimSpace(it.HappenedOn), strings.TrimSpace(it.Mood), strings.TrimSpace(it.Summary), id,
	)
	if err != nil {
		return it, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return it, sql.ErrNoRows
	}
	it.ID = id
	return it, nil
}

func (s *Store) deleteInteraction(id int64) error {
	_, err := s.db.Exec(`DELETE FROM interactions WHERE id=?`, id)
	return err
}

// Gifts

func (s *Store) listGifts(personID int64) ([]Gift, error) {
	var rows *sql.Rows
	var err error
	if personID > 0 {
		rows, err = s.db.Query(`
			SELECT g.id, g.person_id, p.name, g.name, g.status, g.price, g.currency, g.url, g.notes, g.created_at, g.updated_at
			FROM gifts g JOIN people p ON p.id = g.person_id
			WHERE g.person_id = ?
			ORDER BY CASE g.status WHEN 'planned' THEN 0 WHEN 'idea' THEN 1 ELSE 2 END, g.id DESC`, personID)
	} else {
		rows, err = s.db.Query(`
			SELECT g.id, g.person_id, p.name, g.name, g.status, g.price, g.currency, g.url, g.notes, g.created_at, g.updated_at
			FROM gifts g JOIN people p ON p.id = g.person_id
			ORDER BY g.id DESC LIMIT 200`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Gift{}
	for rows.Next() {
		var g Gift
		if err := rows.Scan(&g.ID, &g.PersonID, &g.PersonName, &g.Name, &g.Status, &g.Price, &g.Currency, &g.URL, &g.Notes, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) addGift(g Gift) (Gift, error) {
	now := nowISO()
	if strings.TrimSpace(g.Status) == "" {
		g.Status = "idea"
	}
	if strings.TrimSpace(g.Currency) == "" {
		cur, _ := s.getSetting("currency")
		if cur == "" {
			cur = "IDR"
		}
		g.Currency = cur
	}
	res, err := s.db.Exec(
		`INSERT INTO gifts (person_id, name, status, price, currency, url, notes, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.PersonID, strings.TrimSpace(g.Name), strings.TrimSpace(g.Status), g.Price, strings.TrimSpace(g.Currency), strings.TrimSpace(g.URL), strings.TrimSpace(g.Notes), now, now,
	)
	if err != nil {
		return g, err
	}
	g.ID, _ = res.LastInsertId()
	g.CreatedAt = now
	g.UpdatedAt = now
	return g, nil
}

func (s *Store) updateGift(id int64, g Gift) (Gift, error) {
	now := nowISO()
	res, err := s.db.Exec(
		`UPDATE gifts SET name=?, status=?, price=?, currency=?, url=?, notes=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(g.Name), strings.TrimSpace(g.Status), g.Price, strings.TrimSpace(g.Currency), strings.TrimSpace(g.URL), strings.TrimSpace(g.Notes), now, id,
	)
	if err != nil {
		return g, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return g, sql.ErrNoRows
	}
	g.ID = id
	g.UpdatedAt = now
	return g, nil
}

func (s *Store) deleteGift(id int64) error {
	_, err := s.db.Exec(`DELETE FROM gifts WHERE id=?`, id)
	return err
}

// Debts / IOUs

func (s *Store) getDebt(id int64) (Debt, error) {
	var d Debt
	var settled int
	err := s.db.QueryRow(`
		SELECT d.id, d.person_id, COALESCE(p.name, ''), d.direction, d.amount, d.currency, d.reason, d.happened_on, d.settled, d.settled_at, d.created_at
		FROM debts d
		LEFT JOIN people p ON p.id = d.person_id
		WHERE d.id = ?`, id).
		Scan(&d.ID, &d.PersonID, &d.PersonName, &d.Direction, &d.Amount, &d.Currency, &d.Reason, &d.HappenedOn, &settled, &d.SettledAt, &d.CreatedAt)
	if err != nil {
		return d, err
	}
	d.Settled = settled != 0
	return d, nil
}

func (s *Store) listDebts(personID int64, onlyOpen bool) ([]Debt, error) {
	var clauses []string
	var args []any
	if personID > 0 {
		clauses = append(clauses, "d.person_id = ?")
		args = append(args, personID)
	}
	if onlyOpen {
		clauses = append(clauses, "d.settled = 0")
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT d.id, d.person_id, p.name, d.direction, d.amount, d.currency, d.reason, d.happened_on, d.settled, d.settled_at, d.created_at
		FROM debts d JOIN people p ON p.id = d.person_id
		%s
		ORDER BY d.settled ASC, d.happened_on DESC, d.id DESC LIMIT 300`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Debt{}
	for rows.Next() {
		var d Debt
		var settled int
		if err := rows.Scan(&d.ID, &d.PersonID, &d.PersonName, &d.Direction, &d.Amount, &d.Currency, &d.Reason, &d.HappenedOn, &settled, &d.SettledAt, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Settled = settled != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) addDebt(d Debt) (Debt, error) {
	now := nowISO()
	if d.Direction != "owed" {
		d.Direction = "lent"
	}
	if strings.TrimSpace(d.HappenedOn) == "" {
		d.HappenedOn = todayStr()
	}
	if strings.TrimSpace(d.Currency) == "" {
		cur, _ := s.getSetting("currency")
		if cur == "" {
			cur = "IDR"
		}
		d.Currency = cur
	}
	settledAt := ""
	if d.Settled {
		settledAt = now
	}
	res, err := s.db.Exec(
		`INSERT INTO debts (person_id, direction, amount, currency, reason, happened_on, settled, settled_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.PersonID, d.Direction, d.Amount, strings.ToUpper(strings.TrimSpace(d.Currency)), strings.TrimSpace(d.Reason), strings.TrimSpace(d.HappenedOn), boolInt(d.Settled), settledAt, now,
	)
	if err != nil {
		return d, err
	}
	d.ID, _ = res.LastInsertId()
	d.SettledAt = settledAt
	d.CreatedAt = now
	return d, nil
}

func (s *Store) updateDebt(id int64, d Debt) (Debt, error) {
	if d.Direction != "owed" {
		d.Direction = "lent"
	}
	settledAt := ""
	if d.Settled {
		settledAt = nowISO()
	}
	res, err := s.db.Exec(
		`UPDATE debts SET direction=?, amount=?, currency=?, reason=?, happened_on=?, settled=?, settled_at=? WHERE id=?`,
		d.Direction, d.Amount, strings.ToUpper(strings.TrimSpace(d.Currency)), strings.TrimSpace(d.Reason), strings.TrimSpace(d.HappenedOn), boolInt(d.Settled), settledAt, id,
	)
	if err != nil {
		return d, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return d, sql.ErrNoRows
	}
	d.ID = id
	d.SettledAt = settledAt
	return d, nil
}

func (s *Store) deleteDebt(id int64) error {
	_, err := s.db.Exec(`DELETE FROM debts WHERE id=?`, id)
	return err
}

func (s *Store) debtSummary() ([]DebtSummary, error) {
	rows, err := s.db.Query(`
		SELECT currency,
		       SUM(CASE WHEN direction='lent' THEN amount ELSE 0 END),
		       SUM(CASE WHEN direction='owed' THEN amount ELSE 0 END)
		FROM debts WHERE settled = 0
		GROUP BY currency ORDER BY currency ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DebtSummary{}
	for rows.Next() {
		var ds DebtSummary
		if err := rows.Scan(&ds.Currency, &ds.Lent, &ds.Owed); err != nil {
			return nil, err
		}
		ds.Net = ds.Lent - ds.Owed
		out = append(out, ds)
	}
	return out, rows.Err()
}

// Important Dates

func (s *Store) listImportantDates(personID int64) ([]ImportantDate, error) {
	var rows *sql.Rows
	var err error
	if personID > 0 {
		rows, err = s.db.Query(`
			SELECT d.id, d.person_id, p.name, d.label, d.date_value, d.recurring, d.notes, d.created_at
			FROM important_dates d JOIN people p ON p.id = d.person_id
			WHERE d.person_id = ?
			ORDER BY d.date_value ASC`, personID)
	} else {
		rows, err = s.db.Query(`
			SELECT d.id, d.person_id, p.name, d.label, d.date_value, d.recurring, d.notes, d.created_at
			FROM important_dates d JOIN people p ON p.id = d.person_id
			ORDER BY d.date_value ASC LIMIT 300`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ImportantDate{}
	for rows.Next() {
		var d ImportantDate
		var rec int
		if err := rows.Scan(&d.ID, &d.PersonID, &d.PersonName, &d.Label, &d.DateValue, &rec, &d.Notes, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Recurring = rec != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) addImportantDate(d ImportantDate) (ImportantDate, error) {
	now := nowISO()
	res, err := s.db.Exec(
		`INSERT INTO important_dates (person_id, label, date_value, recurring, notes, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		d.PersonID, strings.TrimSpace(d.Label), strings.TrimSpace(d.DateValue), boolInt(d.Recurring), strings.TrimSpace(d.Notes), now,
	)
	if err != nil {
		return d, err
	}
	d.ID, _ = res.LastInsertId()
	d.CreatedAt = now
	return d, nil
}

func (s *Store) deleteImportantDate(id int64) error {
	_, err := s.db.Exec(`DELETE FROM important_dates WHERE id=?`, id)
	return err
}

func daysUntilDate(dateStr string, recurring bool, today time.Time) (int, bool) {
	ds := strings.TrimSpace(dateStr)
	if ds == "" {
		return 0, false
	}
	if !recurring && len(ds) == 10 {
		t, err := time.Parse("2006-01-02", ds)
		if err != nil {
			return 0, false
		}
		target := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, today.Location())
		days := int(target.Sub(today).Hours() / 24)
		return days, days >= 0
	}
	var m, d int
	switch len(ds) {
	case 10:
		t, err := time.Parse("2006-01-02", ds)
		if err != nil {
			return 0, false
		}
		m, d = int(t.Month()), t.Day()
	case 5:
		t, err := time.Parse("01-02", ds)
		if err != nil {
			return 0, false
		}
		m, d = int(t.Month()), t.Day()
	default:
		return 0, false
	}
	next := time.Date(today.Year(), time.Month(m), d, 0, 0, 0, 0, today.Location())
	if next.Before(today) {
		next = time.Date(today.Year()+1, time.Month(m), d, 0, 0, 0, 0, today.Location())
	}
	return int(next.Sub(today).Hours() / 24), true
}

func (s *Store) upcomingEvents(withinDays int) ([]UpcomingEvent, error) {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	out := []UpcomingEvent{}

	people, err := s.listPeople("", "")
	if err != nil {
		return nil, err
	}
	for _, p := range people {
		if days, ok := daysUntilDate(p.Birthday, true, today); ok && days <= withinDays {
			out = append(out, UpcomingEvent{
				PersonID: p.ID,
				Name:     p.Name,
				Relation: p.Relation,
				Label:    "Birthday",
				DateStr:  p.Birthday,
				DaysAway: days,
				Kind:     "birthday",
			})
		}
	}

	dates, err := s.listImportantDates(0)
	if err == nil {
		for _, d := range dates {
			if days, ok := daysUntilDate(d.DateValue, d.Recurring, today); ok && days <= withinDays {
				out = append(out, UpcomingEvent{
					PersonID: d.PersonID,
					Name:     d.PersonName,
					Label:    d.Label,
					DateStr:  d.DateValue,
					DaysAway: days,
					Kind:     "date",
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].DaysAway != out[j].DaysAway {
			return out[i].DaysAway < out[j].DaysAway
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// vCard (.vcf) importer — handles FN, N, TEL, EMAIL, BDAY, ORG, TITLE, ADR, NOTE
func parseVCard(raw string) []Person {
	var people []Person
	lines := unfoldVCardLines(raw)
	var cur *Person
	for _, ln := range lines {
		up := strings.ToUpper(ln)
		if up == "BEGIN:VCARD" {
			cur = &Person{Relation: "acquaintance"}
			continue
		}
		if up == "END:VCARD" {
			if cur != nil && strings.TrimSpace(cur.Name) != "" {
				people = append(people, *cur)
			}
			cur = nil
			continue
		}
		if cur == nil {
			continue
		}
		idx := strings.IndexByte(ln, ':')
		if idx <= 0 {
			continue
		}
		keyPart := strings.ToUpper(ln[:idx])
		val := strings.TrimSpace(ln[idx+1:])
		if val == "" {
			continue
		}
		baseKey := keyPart
		if sc := strings.IndexByte(baseKey, ';'); sc > 0 {
			baseKey = baseKey[:sc]
		}
		switch baseKey {
		case "FN":
			cur.Name = val
		case "N":
			if cur.Name == "" {
				parts := strings.Split(val, ";")
				if len(parts) >= 2 {
					cur.Name = strings.TrimSpace(parts[1] + " " + parts[0])
				} else {
					cur.Name = strings.TrimSpace(parts[0])
				}
			}
		case "TEL":
			if cur.Contact == "" {
				cur.Contact = val
			} else {
				cur.Notes = appendNoteLine(cur.Notes, "Phone: "+val)
			}
		case "EMAIL":
			if cur.Contact == "" {
				cur.Contact = val
			} else {
				cur.Notes = appendNoteLine(cur.Notes, "Email: "+val)
			}
		case "ORG":
			cur.Company = strings.ReplaceAll(val, ";", " ")
		case "TITLE":
			cur.Role = val
		case "BDAY":
			cleaned := strings.ReplaceAll(strings.TrimPrefix(val, "--"), "-", "")
			if len(cleaned) == 8 {
				cur.Birthday = cleaned[0:4] + "-" + cleaned[4:6] + "-" + cleaned[6:8]
			} else if len(cleaned) == 4 {
				cur.Birthday = cleaned[0:2] + "-" + cleaned[2:4]
			}
		case "NOTE":
			cur.Notes = appendNoteLine(cur.Notes, strings.ReplaceAll(val, "\\n", "\n"))
		}
	}
	return people
}

func unfoldVCardLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	var out []string
	for _, ln := range strings.Split(raw, "\n") {
		if (strings.HasPrefix(ln, " ") || strings.HasPrefix(ln, "\t")) && len(out) > 0 {
			out[len(out)-1] += strings.TrimLeft(ln, " \t")
		} else if strings.TrimSpace(ln) != "" {
			out = append(out, strings.TrimSpace(ln))
		}
	}
	return out
}

func appendNoteLine(existing, line string) string {
	if strings.TrimSpace(existing) == "" {
		return line
	}
	return existing + "\n" + line
}
