package main

import (
	"net/http"
	"strings"
	"time"
)

// handleBriefing returns a single ultra-compact, scope-filtered JSON snapshot
// designed for low-token daily checks by automations and scoped clients.
func (srv *Server) handleBriefing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tok := authTokenFromCtx(r)
	now := time.Now()
	today := now.Format("2006-01-02")
	resp := map[string]any{
		"date": today,
		"time": now.Format("15:04"),
	}

	if tok == nil || tok.hasScope("tasks:read") {
		tasks, _ := srv.store.listTasks("open", "", 0)
		type slimTask struct {
			ID       int64  `json:"id"`
			Title    string `json:"title"`
			DueDate  string `json:"due_date,omitempty"`
			DueTime  string `json:"due_time,omitempty"`
			Priority string `json:"priority,omitempty"`
		}
		due := []slimTask{}
		for _, t := range tasks {
			if t.DueDate != "" && t.DueDate <= today {
				p := ""
				if t.Priority != "normal" {
					p = t.Priority
				}
				due = append(due, slimTask{ID: t.ID, Title: t.Title, DueDate: t.DueDate, DueTime: t.DueTime, Priority: p})
				if len(due) >= 12 {
					break
				}
			}
		}
		resp["tasks_open"] = len(tasks)
		resp["tasks_due"] = due
	}

	if tok == nil || tok.hasScope("chat:read") {
		rooms, _ := srv.store.listChatRooms()
		type slimRoom struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Unread  int64  `json:"unread"`
			Preview string `json:"preview,omitempty"`
		}
		unread := []slimRoom{}
		for _, rm := range rooms {
			if tok != nil && !tok.allowsRoom(rm.ID) {
				continue
			}
			if rm.UnreadCount > 0 {
				pv := strings.ReplaceAll(rm.LastMessage, "\n", " ")
				if len(pv) > 80 {
					pv = pv[:80] + "…"
				}
				unread = append(unread, slimRoom{ID: rm.ID, Name: rm.Name, Unread: rm.UnreadCount, Preview: pv})
			}
		}
		resp["unread_rooms"] = unread
	}

	if tok == nil || tok.hasScope("notes:read") {
		notes, _ := srv.store.listNotes("", today, "", 20)
		resp["notes_today"] = len(notes)
	}

	if tok == nil || tok.hasScope("money:read") {
		debts, _ := srv.store.listDebts(0, true)
		resp["debts_open"] = len(debts)
		subs, _ := srv.store.listSubscriptions(false)
		weekOut := now.AddDate(0, 0, 7).Format("2006-01-02")
		type slimBill struct {
			Name     string  `json:"name"`
			Amount   float64 `json:"amount"`
			Currency string  `json:"currency"`
			Due      string  `json:"due"`
		}
		bills := []slimBill{}
		for _, sb := range subs {
			if sb.NextDue != "" && sb.NextDue <= weekOut {
				bills = append(bills, slimBill{Name: sb.Name, Amount: sb.Amount, Currency: sb.Currency, Due: sb.NextDue})
				if len(bills) >= 6 {
					break
				}
			}
		}
		resp["bills_due_7d"] = bills
	}

	if tok == nil || tok.hasScope("people:read") {
		evs, _ := srv.store.upcomingEvents(7)
		type slimEvent struct {
			Name  string `json:"name"`
			Label string `json:"label"`
			Date  string `json:"date"`
		}
		out := []slimEvent{}
		for _, ev := range evs {
			out = append(out, slimEvent{Name: ev.Name, Label: ev.Label, Date: ev.DateStr})
			if len(out) >= 6 {
				break
			}
		}
		resp["dates_7d"] = out
	}

	writeJSON(w, http.StatusOK, resp)
}
