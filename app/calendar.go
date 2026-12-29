package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type CalendarItem struct {
	Date     string `json:"date"` // YYYY-MM-DD
	Kind     string `json:"kind"` // birthday, date, task, bill, note, interaction
	Title    string `json:"title"`
	Sub      string `json:"sub,omitempty"`
	PersonID int64  `json:"person_id,omitempty"`
	Done     bool   `json:"done,omitempty"`
}

func (s *Store) calendarEvents(month string) ([]CalendarItem, error) {
	month = strings.TrimSpace(month)
	if month == "" {
		month = time.Now().Format("2006-01")
	}
	mt, err := time.Parse("2006-01", month)
	if err != nil {
		return nil, fmt.Errorf("invalid month format, use YYYY-MM")
	}
	year := mt.Year()
	mon := mt.Month()
	monStr := fmt.Sprintf("%02d", int(mon))

	out := []CalendarItem{}

	// 1. Birthdays
	people, _ := s.listPeople("", "")
	for _, p := range people {
		ds := strings.TrimSpace(p.Birthday)
		if len(ds) == 10 && ds[5:7] == monStr {
			out = append(out, CalendarItem{
				Date:     fmt.Sprintf("%04d-%s-%s", year, ds[5:7], ds[8:10]),
				Kind:     "birthday",
				Title:    p.Name + " — Birthday",
				Sub:      p.Relation,
				PersonID: p.ID,
			})
		} else if len(ds) == 5 && ds[0:2] == monStr {
			out = append(out, CalendarItem{
				Date:     fmt.Sprintf("%04d-%s-%s", year, ds[0:2], ds[3:5]),
				Kind:     "birthday",
				Title:    p.Name + " — Birthday",
				Sub:      p.Relation,
				PersonID: p.ID,
			})
		}
	}

	// 2. Important dates
	dates, _ := s.listImportantDates(0)
	for _, d := range dates {
		ds := strings.TrimSpace(d.DateValue)
		if d.Recurring {
			if len(ds) == 10 && ds[5:7] == monStr {
				out = append(out, CalendarItem{
					Date:     fmt.Sprintf("%04d-%s-%s", year, ds[5:7], ds[8:10]),
					Kind:     "date",
					Title:    d.PersonName + " — " + d.Label,
					PersonID: d.PersonID,
				})
			} else if len(ds) == 5 && ds[0:2] == monStr {
				out = append(out, CalendarItem{
					Date:     fmt.Sprintf("%04d-%s-%s", year, ds[0:2], ds[3:5]),
					Kind:     "date",
					Title:    d.PersonName + " — " + d.Label,
					PersonID: d.PersonID,
				})
			}
		} else if strings.HasPrefix(ds, month+"-") {
			out = append(out, CalendarItem{
				Date:     ds,
				Kind:     "date",
				Title:    d.PersonName + " — " + d.Label,
				PersonID: d.PersonID,
			})
		}
	}

	// 3. Tasks with due_date in this month
	tasks, _ := s.listTasks("all", "", 0)
	for _, t := range tasks {
		if strings.HasPrefix(t.DueDate, month+"-") {
			var pid int64
			if t.PersonID != nil {
				pid = *t.PersonID
			}
			sub := t.Priority
			if t.DueTime != "" {
				sub = t.DueTime + " · " + t.Priority
			}
			out = append(out, CalendarItem{
				Date:     t.DueDate,
				Kind:     "task",
				Title:    t.Title,
				Sub:      sub,
				PersonID: pid,
				Done:     t.Done,
			})
		}
	}

	// 4. Active subscriptions / recurring bills due in this month
	subs, _ := s.listSubscriptions(false)
	for _, sub := range subs {
		if strings.HasPrefix(sub.NextDue, month+"-") {
			out = append(out, CalendarItem{
				Date:  sub.NextDue,
				Kind:  "bill",
				Title: fmt.Sprintf("%s (%.0f %s)", sub.Name, sub.Amount, sub.Currency),
				Sub:   sub.Cycle,
			})
		}
	}

	// 5. Journal notes in this month
	rows, err := s.db.Query(`SELECT note_date, title, mood FROM notes WHERE substr(note_date, 1, 7) = ? ORDER BY note_date ASC, id ASC`, month)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var nd, title, mood string
			if err := rows.Scan(&nd, &title, &mood); err == nil {
				if title == "" {
					title = "Journal Entry"
				}
				out = append(out, CalendarItem{
					Date:  nd,
					Kind:  "note",
					Title: title,
					Sub:   mood,
				})
			}
		}
	}

	// 6. Interactions in this month
	irows, err := s.db.Query(`
		SELECT i.happened_on, i.person_id, p.name, i.kind, i.summary
		FROM interactions i JOIN people p ON p.id = i.person_id
		WHERE substr(i.happened_on, 1, 7) = ?
		ORDER BY i.happened_on ASC, i.id ASC`, month)
	if err == nil {
		defer irows.Close()
		for irows.Next() {
			var d, name, kind, sum string
			var pid int64
			if err := irows.Scan(&d, &pid, &name, &kind, &sum); err == nil {
				if len(sum) > 60 {
					sum = sum[:60] + "…"
				}
				out = append(out, CalendarItem{
					Date:     d,
					Kind:     "interaction",
					Title:    name + " (" + kind + ")",
					Sub:      sum,
					PersonID: pid,
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}
