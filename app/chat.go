package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ChatRoom struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	MsgCount    int64  `json:"msg_count"`
	UnreadCount int64  `json:"unread_count"`
	LastMessage string `json:"last_message"`
	LastAt      string `json:"last_at"`
	BGFileID    *int64 `json:"bg_file_id,omitempty"`
	BGDim       string `json:"bg_dim,omitempty"`
	TTLSeconds  int    `json:"ttl_seconds"`
	Archived    bool   `json:"archived"`
	IsPeer      bool   `json:"is_peer"`
	CreatedAt   string `json:"created_at"`
}

type ChatReplyPreview struct {
	ID      int64  `json:"id"`
	Sender  string `json:"sender"`
	Body    string `json:"body"`
	HasFile bool   `json:"has_file"`
}

type ChatReactionSummary struct {
	Emoji  string   `json:"emoji"`
	Count  int      `json:"count"`
	Actors []string `json:"actors"`
}

type ChatMessage struct {
	ID            int64                 `json:"id"`
	RoomID        int64                 `json:"room_id"`
	Sender        string                `json:"sender"`
	Body          string                `json:"body"`
	FileID        *int64                `json:"file_id,omitempty"`
	File          *FileItem             `json:"file,omitempty"`
	ReplyToID     *int64                `json:"reply_to_id,omitempty"`
	ReplyPreview  *ChatReplyPreview     `json:"reply_preview,omitempty"`
	Reactions     []ChatReactionSummary `json:"reactions,omitempty"`
	Pinned        bool                  `json:"pinned"`
	ExpiresAt     string                `json:"expires_at,omitempty"`
	BurnAfterRead bool                  `json:"burn_after_read,omitempty"`
	IsBot         bool                  `json:"is_bot,omitempty"`
	ActorToken    string                `json:"actor_token,omitempty"`
	CreatedAt     string                `json:"created_at"`
}

type ChatEvent struct {
	Type       string          `json:"type"` // message_created, message_updated, message_deleted, room_created, room_deleted, bg_updated, typing, read, call_signal
	RoomID     int64           `json:"room_id,omitempty"`
	ID         int64           `json:"id,omitempty"`
	Actor      string          `json:"actor,omitempty"`
	LastReadID int64           `json:"last_read_id,omitempty"`
	Signal     json.RawMessage `json:"signal,omitempty"`
	Message    *ChatMessage    `json:"message,omitempty"`
	Room       *ChatRoom       `json:"room,omitempty"`
}

var (
	roomReadMu    sync.Mutex
	roomReadState = map[int64]map[string]int64{}
)

func setRoomRead(roomID int64, actor string, msgID int64) bool {
	actor = cleanGuestName(actor)
	if roomID <= 0 || actor == "" || msgID <= 0 {
		return false
	}
	roomReadMu.Lock()
	defer roomReadMu.Unlock()
	if roomReadState[roomID] == nil {
		roomReadState[roomID] = map[string]int64{}
	}
	if msgID <= roomReadState[roomID][actor] {
		return false
	}
	roomReadState[roomID][actor] = msgID
	return true
}

func getRoomReadState(roomID int64) map[string]int64 {
	roomReadMu.Lock()
	defer roomReadMu.Unlock()
	out := map[string]int64{}
	for k, v := range roomReadState[roomID] {
		out[k] = v
	}
	return out
}

func (s *Store) setRoomReadDB(roomID int64, actor string, msgID int64) bool {
	actor = cleanGuestName(actor)
	if roomID <= 0 || actor == "" || msgID <= 0 {
		return false
	}
	var cur int64
	_ = s.db.QueryRow(`SELECT last_read_id FROM chat_read_state WHERE room_id = ? AND LOWER(actor) = LOWER(?)`, roomID, actor).Scan(&cur)
	if msgID <= cur {
		// Keep in-memory cache warmed.
		if cur > 0 {
			setRoomRead(roomID, actor, cur)
		}
		return false
	}
	_, _ = s.db.Exec(
		`INSERT INTO chat_read_state (room_id, actor, last_read_id, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(room_id, actor) DO UPDATE SET last_read_id = MAX(chat_read_state.last_read_id, excluded.last_read_id), updated_at = excluded.updated_at`,
		roomID, actor, msgID, nowISO(),
	)
	setRoomRead(roomID, actor, msgID)
	return true
}

func (s *Store) getRoomReadStateDB(roomID int64) map[string]int64 {
	out := getRoomReadState(roomID)
	rows, err := s.db.Query(`SELECT actor, last_read_id FROM chat_read_state WHERE room_id = ?`, roomID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var actor string
		var id int64
		if err := rows.Scan(&actor, &id); err == nil && id > out[actor] {
			out[actor] = id
			setRoomRead(roomID, actor, id)
		}
	}
	return out
}

type chatBroker struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
}

func newChatBroker() *chatBroker {
	return &chatBroker{clients: make(map[chan []byte]struct{})}
}

func (b *chatBroker) subscribe() chan []byte {
	ch := make(chan []byte, 32)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *chatBroker) unsubscribe(ch chan []byte) {
	b.mu.Lock()
	if _, ok := b.clients[ch]; ok {
		delete(b.clients, ch)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *chatBroker) publish(ev ChatEvent) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	b.mu.Lock()
	for ch := range b.clients {
		select {
		case ch <- data:
		default:
			// Slow client drops frame rather than blocking publisher or growing RAM
		}
	}
	b.mu.Unlock()
}

var liveChat = newChatBroker()

func (s *Store) ensureDefaultChatRoom() error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM chat_rooms`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		_, err := s.db.Exec(`INSERT OR IGNORE INTO chat_rooms (name, created_at) VALUES ('General', ?)`, nowISO())
		return err
	}
	return nil
}

func (s *Store) listChatRooms() ([]ChatRoom, error) {
	owner, _ := s.getSetting("owner")
	owner = strings.TrimSpace(owner)
	if owner == "" {
		owner = "Me"
	}
	rows, err := s.db.Query(`
		SELECT r.id, r.name, r.bg_file_id, r.bg_dim, r.ttl_seconds, r.archived, r.created_at,
		       COUNT(m.id),
		       COALESCE((SELECT CASE WHEN cm.burn_after_read = 1 THEN '🔥 Burn message' WHEN cm.body != '' THEN cm.body ELSE COALESCE(f.orig_name, '[media]') END
		                 FROM chat_messages cm LEFT JOIN files f ON f.id = cm.file_id
		                 WHERE cm.room_id = r.id ORDER BY cm.id DESC LIMIT 1), ''),
		       COALESCE(MAX(m.created_at), ''),
		       EXISTS(SELECT 1 FROM peer_nodes pn WHERE pn.room_id = r.id AND pn.status = 'active'),
		       COALESCE((SELECT COUNT(*) FROM chat_messages um
		                 JOIN chat_read_state rs ON rs.room_id = um.room_id AND LOWER(rs.actor) = LOWER(?)
		                 WHERE um.room_id = r.id AND rs.last_read_id > 0 AND um.id > rs.last_read_id AND LOWER(um.sender) != LOWER(?)), 0)
		FROM chat_rooms r
		LEFT JOIN chat_messages m ON m.room_id = r.id
		GROUP BY r.id
		ORDER BY r.id ASC`, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatRoom{}
	for rows.Next() {
		var rm ChatRoom
		var bgID sql.NullInt64
		var isPeerInt, archivedInt int
		if err := rows.Scan(&rm.ID, &rm.Name, &bgID, &rm.BGDim, &rm.TTLSeconds, &archivedInt, &rm.CreatedAt, &rm.MsgCount, &rm.LastMessage, &rm.LastAt, &isPeerInt, &rm.UnreadCount); err != nil {
			return nil, err
		}
		rm.Archived = archivedInt != 0
		rm.IsPeer = isPeerInt == 1
		if bgID.Valid {
			v := bgID.Int64
			rm.BGFileID = &v
		}
		if rm.BGDim == "" {
			rm.BGDim = "0.65"
		}
		out = append(out, rm)
	}
	return out, rows.Err()
}

func (s *Store) listChatRoomMedia(roomID int64) ([]FileItem, error) {
	rows, err := s.db.Query(`
		SELECT f.id, f.orig_name, f.stored_name, f.mime_type, f.size_bytes, f.entity_type, f.entity_id, f.notes, f.created_at
		FROM chat_messages m
		JOIN files f ON f.id = m.file_id
		WHERE m.room_id = ? AND m.burn_after_read = 0
		ORDER BY m.id DESC
		LIMIT 200`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FileItem{}
	for rows.Next() {
		var f FileItem
		if err := rows.Scan(&f.ID, &f.OrigName, &f.StoredName, &f.MimeType, &f.SizeBytes, &f.EntityType, &f.EntityID, &f.Notes, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) purgeExpiredChatMessages() int {
	now := time.Now().Format(time.RFC3339)
	rows, err := s.db.Query(`SELECT id, room_id, file_id FROM chat_messages WHERE expires_at != '' AND expires_at <= ?`, now)
	if err != nil {
		return 0
	}
	type expRow struct {
		id, roomID int64
		fileID     sql.NullInt64
	}
	var list []expRow
	for rows.Next() {
		var r expRow
		if rows.Scan(&r.id, &r.roomID, &r.fileID) == nil {
			list = append(list, r)
		}
	}
	_ = rows.Close()
	for _, r := range list {
		_, _ = s.db.Exec(`DELETE FROM chat_messages WHERE id = ?`, r.id)
		if r.fileID.Valid {
			_ = s.deleteFile(r.fileID.Int64)
		}
		liveChat.publish(ChatEvent{Type: "message_deleted", RoomID: r.roomID, ID: r.id})
	}
	return len(list)
}

func (s *Store) updateChatRoomBG(roomID int64, bgFileID *int64, clearBG bool, bgDim *string, ttlSeconds *int, archived *bool) (ChatRoom, error) {
	var curID sql.NullInt64
	var curDim, name, created string
	var curTTL, curArchived int
	if err := s.db.QueryRow(`SELECT name, bg_file_id, bg_dim, ttl_seconds, archived, created_at FROM chat_rooms WHERE id = ?`, roomID).
		Scan(&name, &curID, &curDim, &curTTL, &curArchived, &created); err != nil {
		return ChatRoom{}, err
	}
	var dbBG any
	if clearBG {
		curID = sql.NullInt64{}
	} else if bgFileID != nil && *bgFileID > 0 {
		f, err := s.getFile(*bgFileID)
		if err != nil || !strings.HasPrefix(strings.ToLower(f.MimeType), "image/") {
			return ChatRoom{}, errors.New("background must be an existing image file")
		}
		curID = sql.NullInt64{Int64: *bgFileID, Valid: true}
	}
	if curID.Valid {
		dbBG = curID.Int64
	}
	if bgDim != nil {
		d, err := strconv.ParseFloat(strings.TrimSpace(*bgDim), 64)
		if err != nil {
			d = 0.65
		}
		if d < 0 {
			d = 0
		}
		if d > 0.95 {
			d = 0.95
		}
		curDim = strconv.FormatFloat(d, 'f', 2, 64)
	}
	if curDim == "" {
		curDim = "0.65"
	}
	if ttlSeconds != nil {
		v := *ttlSeconds
		if v < 0 {
			v = 0
		}
		curTTL = v
	}
	if archived != nil {
		if *archived {
			curArchived = 1
		} else {
			curArchived = 0
		}
	}
	if _, err := s.db.Exec(`UPDATE chat_rooms SET bg_file_id = ?, bg_dim = ?, ttl_seconds = ?, archived = ? WHERE id = ?`, dbBG, curDim, curTTL, curArchived, roomID); err != nil {
		return ChatRoom{}, err
	}
	rm := ChatRoom{ID: roomID, Name: name, BGDim: curDim, TTLSeconds: curTTL, Archived: curArchived != 0, CreatedAt: created}
	if curID.Valid {
		v := curID.Int64
		rm.BGFileID = &v
	}
	return rm, nil
}

func (s *Store) createChatRoom(name string) (ChatRoom, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ChatRoom{}, errors.New("room name is required")
	}
	if len(name) > 48 {
		name = name[:48]
	}
	ts := nowISO()
	res, err := s.db.Exec(`INSERT INTO chat_rooms (name, created_at) VALUES (?, ?)`, name, ts)
	if err != nil {
		return ChatRoom{}, err
	}
	id, _ := res.LastInsertId()
	return ChatRoom{ID: id, Name: name, CreatedAt: ts}, nil
}

func (s *Store) deleteChatRoom(id int64) error {
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM chat_rooms`).Scan(&total); err != nil {
		return err
	}
	if total <= 1 {
		return errors.New("cannot delete the last remaining room")
	}
	// Collect chat files before cascade deleting messages
	frows, err := s.db.Query(`
		SELECT f.id FROM chat_messages m
		JOIN files f ON f.id = m.file_id
		WHERE m.room_id = ? AND f.entity_type = 'chat'`, id)
	var fileIDs []int64
	if err == nil {
		for frows.Next() {
			var fid int64
			if frows.Scan(&fid) == nil {
				fileIDs = append(fileIDs, fid)
			}
		}
		_ = frows.Close()
	}
	res, err := s.db.Exec(`DELETE FROM chat_rooms WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	for _, fid := range fileIDs {
		_ = s.deleteFile(fid)
	}
	return nil
}

func (s *Store) scanChatMessage(row interface{ Scan(...any) error }) (ChatMessage, error) {
	var m ChatMessage
	var pinned, burn, isBot int
	var fileID, replyID sql.NullInt64
	var fOrig, fStored, fMime, fEntity, fNotes, fCreated sql.NullString
	var fSize, fEntityID sql.NullInt64
	err := row.Scan(
		&m.ID, &m.RoomID, &m.Sender, &m.Body, &fileID, &replyID, &pinned, &m.ExpiresAt, &burn, &isBot, &m.ActorToken, &m.CreatedAt,
		&fOrig, &fStored, &fMime, &fSize, &fEntity, &fEntityID, &fNotes, &fCreated,
	)
	if err != nil {
		return m, err
	}
	m.Pinned = pinned == 1
	m.BurnAfterRead = burn == 1
	m.IsBot = isBot == 1
	if replyID.Valid {
		v := replyID.Int64
		m.ReplyToID = &v
	}
	if fileID.Valid && fOrig.Valid {
		fid := fileID.Int64
		m.FileID = &fid
		m.File = &FileItem{
			ID:         fid,
			OrigName:   fOrig.String,
			StoredName: fStored.String,
			MimeType:   fMime.String,
			SizeBytes:  fSize.Int64,
			EntityType: fEntity.String,
			EntityID:   fEntityID.Int64,
			Notes:      fNotes.String,
			CreatedAt:  fCreated.String,
		}
	}
	return m, nil
}

const chatMsgSelect = `
SELECT m.id, m.room_id, m.sender, m.body, m.file_id, m.reply_to_id, m.pinned, m.expires_at, m.burn_after_read, m.is_bot, m.actor_token, m.created_at,
       f.orig_name, f.stored_name, f.mime_type, f.size_bytes, f.entity_type, f.entity_id, f.notes, f.created_at
FROM chat_messages m
LEFT JOIN files f ON f.id = m.file_id `

func (s *Store) enrichChatMessages(msgs []ChatMessage) {
	if len(msgs) == 0 {
		return
	}
	// 1. Batch-load reply previews
	rSet := map[int64]bool{}
	var rArgs []any
	var rPh []string
	var mArgs []any
	var mPh []string
	for _, m := range msgs {
		mArgs = append(mArgs, m.ID)
		mPh = append(mPh, "?")
		if m.ReplyToID != nil && *m.ReplyToID > 0 && !rSet[*m.ReplyToID] {
			rSet[*m.ReplyToID] = true
			rArgs = append(rArgs, *m.ReplyToID)
			rPh = append(rPh, "?")
		}
	}
	previews := map[int64]ChatReplyPreview{}
	if len(rArgs) > 0 {
		rows, err := s.db.Query(
			`SELECT id, sender, body, file_id FROM chat_messages WHERE id IN (`+strings.Join(rPh, ",")+`)`,
			rArgs...,
		)
		if err == nil {
			for rows.Next() {
				var p ChatReplyPreview
				var fid sql.NullInt64
				if rows.Scan(&p.ID, &p.Sender, &p.Body, &fid) == nil {
					p.HasFile = fid.Valid
					runes := []rune(p.Body)
					if len(runes) > 90 {
						p.Body = string(runes[:90]) + "…"
					}
					previews[p.ID] = p
				}
			}
			_ = rows.Close()
		}
	}

	// 2. Batch-load reactions
	type rKey struct {
		msgID int64
		emoji string
	}
	reactMap := map[int64]map[string][]string{}
	reactOrder := map[int64][]string{}
	rows, err := s.db.Query(
		`SELECT message_id, emoji, actor FROM chat_reactions WHERE message_id IN (`+strings.Join(mPh, ",")+`) ORDER BY created_at ASC`,
		mArgs...,
	)
	if err == nil {
		for rows.Next() {
			var mid int64
			var emoji, actor string
			if rows.Scan(&mid, &emoji, &actor) == nil {
				if reactMap[mid] == nil {
					reactMap[mid] = map[string][]string{}
				}
				if _, seen := reactMap[mid][emoji]; !seen {
					reactOrder[mid] = append(reactOrder[mid], emoji)
				}
				reactMap[mid][emoji] = append(reactMap[mid][emoji], actor)
			}
		}
		_ = rows.Close()
	}

	for i := range msgs {
		if msgs[i].ReplyToID != nil {
			if p, ok := previews[*msgs[i].ReplyToID]; ok {
				cp := p
				msgs[i].ReplyPreview = &cp
			}
		}
		if ord := reactOrder[msgs[i].ID]; len(ord) > 0 {
			for _, em := range ord {
				actors := reactMap[msgs[i].ID][em]
				msgs[i].Reactions = append(msgs[i].Reactions, ChatReactionSummary{
					Emoji:  em,
					Count:  len(actors),
					Actors: actors,
				})
			}
		}
	}
}

func (s *Store) getChatMessage(id int64) (ChatMessage, error) {
	m, err := s.scanChatMessage(s.db.QueryRow(chatMsgSelect+`WHERE m.id = ?`, id))
	if err != nil {
		return m, err
	}
	sl := []ChatMessage{m}
	s.enrichChatMessages(sl)
	return sl[0], nil
}

func (s *Store) listChatMessages(roomID int64, query string, onlyPinned bool, beforeID int64, limit int) ([]ChatMessage, error) {
	return s.listChatMessagesFiltered(roomID, query, onlyPinned, beforeID, 0, false, limit)
}

func (s *Store) listChatMessagesFiltered(roomID int64, query string, onlyPinned bool, beforeID, sinceID int64, excludeBots bool, limit int) ([]ChatMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 80
	}
	where := []string{"m.room_id = ?"}
	args := []any{roomID}
	if onlyPinned {
		where = append(where, "m.pinned = 1")
	}
	if beforeID > 0 {
		where = append(where, "m.id < ?")
		args = append(args, beforeID)
	}
	if sinceID > 0 {
		where = append(where, "m.id > ?")
		args = append(args, sinceID)
	}
	if excludeBots {
		where = append(where, "m.is_bot = 0")
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		where = append(where, "(m.body LIKE ? OR m.sender LIKE ? OR COALESCE(f.orig_name, '') LIKE ?)")
		args = append(args, like, like, like)
	}
	args = append(args, limit)
	order := "DESC"
	if sinceID > 0 {
		order = "ASC"
	}
	sqlStr := chatMsgSelect + "WHERE " + strings.Join(where, " AND ") + " ORDER BY m.id " + order + " LIMIT ?"
	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rev := []ChatMessage{}
	for rows.Next() {
		m, err := s.scanChatMessage(rows)
		if err != nil {
			return nil, err
		}
		rev = append(rev, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if sinceID > 0 {
		s.enrichChatMessages(rev)
		return rev, nil
	}
	// Reverse to chronological order (oldest -> newest)
	out := make([]ChatMessage, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	s.enrichChatMessages(out)
	return out, nil
}

func (s *Store) createChatMessage(roomID int64, sender, body string, fileID *int64) (ChatMessage, error) {
	return s.createChatMessageWithReply(roomID, sender, body, fileID, nil)
}

func (s *Store) createChatMessageWithReply(roomID int64, sender, body string, fileID, replyToID *int64) (ChatMessage, error) {
	return s.createChatMessageFull(roomID, sender, body, fileID, replyToID, false)
}

func (s *Store) createChatMessageFull(roomID int64, sender, body string, fileID, replyToID *int64, burnAfterRead bool) (ChatMessage, error) {
	return s.createChatMessageAttributed(roomID, sender, body, fileID, replyToID, burnAfterRead, false, "")
}

func (s *Store) createChatMessageAttributed(roomID int64, sender, body string, fileID, replyToID *int64, burnAfterRead, isBot bool, actorToken string) (ChatMessage, error) {
	if roomID <= 0 {
		if err := s.db.QueryRow(`SELECT id FROM chat_rooms ORDER BY id ASC LIMIT 1`).Scan(&roomID); err != nil {
			return ChatMessage{}, errors.New("no chat room found")
		}
	}
	var ttlSeconds int
	if err := s.db.QueryRow(`SELECT ttl_seconds FROM chat_rooms WHERE id = ?`, roomID).Scan(&ttlSeconds); err != nil {
		return ChatMessage{}, errors.New("room not found")
	}
	var rid any
	if replyToID != nil && *replyToID > 0 {
		var rRoom int64
		if err := s.db.QueryRow(`SELECT room_id FROM chat_messages WHERE id = ?`, *replyToID).Scan(&rRoom); err == nil && rRoom == roomID {
			rid = *replyToID
		}
	}
	sender = strings.TrimSpace(sender)
	if sender == "" {
		if owner, ok := s.getSetting("owner"); ok && strings.TrimSpace(owner) != "" {
			sender = strings.TrimSpace(owner)
		} else {
			sender = "Me"
		}
	}
	if len(sender) > 40 {
		sender = sender[:40]
	}
	body = strings.TrimSpace(body)
	if body == "" && fileID == nil {
		return ChatMessage{}, errors.New("message body or file is required")
	}
	ts := nowISO()
	expAt := ""
	if ttlSeconds > 0 {
		expAt = time.Now().Add(time.Duration(ttlSeconds) * time.Second).Format(time.RFC3339)
	}
	burnInt := 0
	if burnAfterRead {
		burnInt = 1
	}
	var fid any
	if fileID != nil && *fileID > 0 {
		fid = *fileID
	}
	res, err := s.db.Exec(
		`INSERT INTO chat_messages (room_id, sender, body, file_id, reply_to_id, pinned, expires_at, burn_after_read, is_bot, actor_token, created_at) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
		roomID, sender, body, fid, rid, expAt, burnInt, boolInt(isBot), strings.TrimSpace(actorToken), ts,
	)
	if err != nil {
		return ChatMessage{}, err
	}
	id, _ := res.LastInsertId()
	return s.getChatMessage(id)
}

func (s *Store) toggleChatReaction(msgID int64, expectRoomID int64, emoji, actor string) (ChatMessage, error) {
	emoji = strings.TrimSpace(emoji)
	if emoji == "" || len(emoji) > 24 {
		return ChatMessage{}, errors.New("invalid emoji")
	}
	actor = cleanGuestName(actor)
	if actor == "" {
		actor = "Me"
	}
	var roomID int64
	if err := s.db.QueryRow(`SELECT room_id FROM chat_messages WHERE id = ?`, msgID).Scan(&roomID); err != nil {
		return ChatMessage{}, err
	}
	if expectRoomID > 0 && roomID != expectRoomID {
		return ChatMessage{}, sql.ErrNoRows
	}
	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM chat_reactions WHERE message_id = ? AND emoji = ? AND actor = ?`, msgID, emoji, actor).Scan(&exists)
	if exists > 0 {
		_, err := s.db.Exec(`DELETE FROM chat_reactions WHERE message_id = ? AND emoji = ? AND actor = ?`, msgID, emoji, actor)
		if err != nil {
			return ChatMessage{}, err
		}
	} else {
		_, err := s.db.Exec(`INSERT OR IGNORE INTO chat_reactions (message_id, emoji, actor, created_at) VALUES (?, ?, ?, ?)`, msgID, emoji, actor, nowISO())
		if err != nil {
			return ChatMessage{}, err
		}
	}
	return s.getChatMessage(msgID)
}

func (s *Store) updateChatMessage(id int64, body *string, pinned *bool) (ChatMessage, error) {
	cur, err := s.getChatMessage(id)
	if err != nil {
		return ChatMessage{}, err
	}
	newBody := cur.Body
	if body != nil {
		newBody = strings.TrimSpace(*body)
	}
	newPinned := 0
	if cur.Pinned {
		newPinned = 1
	}
	if pinned != nil {
		if *pinned {
			newPinned = 1
		} else {
			newPinned = 0
		}
	}
	if _, err := s.db.Exec(`UPDATE chat_messages SET body = ?, pinned = ? WHERE id = ?`, newBody, newPinned, id); err != nil {
		return ChatMessage{}, err
	}
	return s.getChatMessage(id)
}

func (s *Store) deleteChatMessage(id int64) (int64, error) {
	m, err := s.getChatMessage(id)
	if err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`DELETE FROM chat_messages WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, sql.ErrNoRows
	}
	if m.File != nil && m.File.EntityType == "chat" {
		_ = s.deleteFile(m.File.ID)
	}
	return m.RoomID, nil
}

// HTTP handlers

func (srv *Server) handleChatStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	// Clear per-request write deadline so SSE stays open beyond http.Server.WriteTimeout
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := liveChat.subscribe()
	defer liveChat.unsubscribe(ch)

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case payload, ok := <-ch:
			if !ok {
				return
			}
			_, _ = io.WriteString(w, "data: ")
			_, _ = w.Write(payload)
			_, _ = io.WriteString(w, "\n\n")
			flusher.Flush()
		case <-ticker.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (srv *Server) handleChatRooms(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rooms, err := srv.store.listChatRooms()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if tok := authTokenFromCtx(r); tok != nil && tok.AllowedRoomIDs != "" {
			filtered := []ChatRoom{}
			for _, rm := range rooms {
				if tok.allowsRoom(rm.ID) {
					filtered = append(filtered, rm)
				}
			}
			rooms = filtered
		}
		writeJSON(w, http.StatusOK, rooms)
	case http.MethodPost:
		var body struct {
			Name string `json:"name"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		rm, err := srv.store.createChatRoom(body.Name)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		liveChat.publish(ChatEvent{Type: "room_created", RoomID: rm.ID, ID: rm.ID, Room: &rm})
		writeJSON(w, http.StatusCreated, rm)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleChatRoomByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/chat/rooms/"), "/")
	parts := strings.Split(rest, "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid room id")
		return
	}
	tok := authTokenFromCtx(r)
	if len(parts) == 2 && parts[1] == "alert" {
		if tok != nil && !tok.hasScope("alert:send") {
			writeErr(w, http.StatusForbidden, "token missing required scope: alert:send")
			return
		}
		if tok != nil && !tok.allowsRoom(id) {
			writeErr(w, http.StatusForbidden, "token not allowed in this room")
			return
		}
		srv.handleChatRoomAlert(w, r, id)
		return
	}
	if tok != nil {
		need := "chat:write"
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			need = "chat:read"
		}
		if !tok.hasScope(need) {
			writeErr(w, http.StatusForbidden, "token missing required scope: "+need)
			return
		}
		if !tok.allowsRoom(id) {
			writeErr(w, http.StatusForbidden, "token not allowed in this room")
			return
		}
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "typing":
			if r.Method != http.MethodPost {
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			var body struct {
				Actor string `json:"actor"`
			}
			_ = decodeBody(w, r, &body)
			actor := cleanGuestName(body.Actor)
			if actor == "" {
				actor, _ = srv.store.getSetting("owner")
			}
			liveChat.publish(ChatEvent{Type: "typing", RoomID: id, Actor: actor})
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		case "read":
			if r.Method != http.MethodPost {
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			var body struct {
				Actor      string `json:"actor"`
				LastReadID int64  `json:"last_read_id"`
			}
			if err := decodeBody(w, r, &body); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid JSON")
				return
			}
			actor := cleanGuestName(body.Actor)
			if actor == "" {
				actor, _ = srv.store.getSetting("owner")
			}
			if srv.store.setRoomReadDB(id, actor, body.LastReadID) {
				liveChat.publish(ChatEvent{Type: "read", RoomID: id, Actor: actor, LastReadID: body.LastReadID})
				var readUUID string
				_ = srv.store.db.QueryRow(`SELECT COALESCE(peer_uuid, '') FROM chat_messages WHERE id = ? AND room_id = ?`, body.LastReadID, id).Scan(&readUUID)
				go srv.relayPeerRead(id, actor, readUUID)
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		case "read-state":
			writeJSON(w, http.StatusOK, srv.store.getRoomReadStateDB(id))
			return
		case "media":
			items, err := srv.store.listChatRoomMedia(id)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, items)
			return
		case "signal":
			if r.Method != http.MethodPost {
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			var rmName string
			_ = srv.store.db.QueryRow(`SELECT name FROM chat_rooms WHERE id = ?`, id).Scan(&rmName)
			actor, _ := srv.store.getSetting("owner")
			if strings.TrimSpace(actor) == "" {
				actor = "Owner"
			}
			srv.publishCallSignal(id, rmName, actor, false, r, w)
			return
		case "alert":
			srv.handleChatRoomAlert(w, r, id)
			return
		case "webhook":
			srv.handleChatRoomWebhook(w, r, id)
			return
		}
	}
	if r.Method == http.MethodPatch {
		var body struct {
			BGFileID   *int64  `json:"bg_file_id"`
			ClearBG    bool    `json:"clear_bg"`
			BGDim      *string `json:"bg_dim"`
			TTLSeconds *int    `json:"ttl_seconds"`
			Archived   *bool   `json:"archived"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		rm, err := srv.store.updateChatRoomBG(id, body.BGFileID, body.ClearBG, body.BGDim, body.TTLSeconds, body.Archived)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if body.Archived != nil {
			liveChat.publish(ChatEvent{Type: "room_created", RoomID: id})
		} else {
			liveChat.publish(ChatEvent{Type: "bg_updated", RoomID: id})
		}
		writeJSON(w, http.StatusOK, rm)
		return
	}
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := srv.store.deleteChatRoom(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	liveChat.publish(ChatEvent{Type: "room_deleted", RoomID: id, ID: id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (srv *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		tok := authTokenFromCtx(r)
		roomID, _ := strconv.ParseInt(r.URL.Query().Get("room_id"), 10, 64)
		if roomID <= 0 {
			rooms, err := srv.store.listChatRooms()
			if err == nil {
				for _, rm := range rooms {
					if tok == nil || tok.allowsRoom(rm.ID) {
						roomID = rm.ID
						break
					}
				}
			}
		}
		if tok != nil && !tok.allowsRoom(roomID) {
			writeErr(w, http.StatusForbidden, "token not allowed in this room")
			return
		}
		beforeID, _ := strconv.ParseInt(r.URL.Query().Get("before_id"), 10, 64)
		sinceID, _ := strconv.ParseInt(r.URL.Query().Get("since_id"), 10, 64)
		excludeBots := r.URL.Query().Get("exclude_bots") == "1" || strings.EqualFold(r.URL.Query().Get("exclude_bots"), "true")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		onlyPinned := r.URL.Query().Get("pinned") == "1"
		items, err := srv.store.listChatMessagesFiltered(roomID, r.URL.Query().Get("q"), onlyPinned, beforeID, sinceID, excludeBots, limit)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)

	case http.MethodPost:
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ct, "multipart/form-data") {
			srv.handleChatMultipartUpload(w, r)
			return
		}
		var body struct {
			RoomID        int64  `json:"room_id"`
			Sender        string `json:"sender"`
			Body          string `json:"body"`
			FileID        *int64 `json:"file_id"`
			ReplyToID     *int64 `json:"reply_to_id"`
			BurnAfterRead bool   `json:"burn_after_read"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		tok := authTokenFromCtx(r)
		if tok != nil && body.RoomID > 0 && !tok.allowsRoom(body.RoomID) {
			writeErr(w, http.StatusForbidden, "token not allowed in this room")
			return
		}
		var isBot bool
		var actorTok string
		if tok != nil {
			isBot = tok.IsBot
			actorTok = tok.Name
		}
		postBody := body.Body
		if isBot {
			postBody, _ = srv.store.redactKnownSecrets(postBody)
		}
		msg, err := srv.store.createChatMessageAttributed(body.RoomID, body.Sender, postBody, body.FileID, body.ReplyToID, body.BurnAfterRead, isBot, actorTok)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "chat_send", "chat_room", msg.RoomID)
		liveChat.publish(ChatEvent{Type: "message_created", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
		srv.enqueuePeerMessage(msg)
		srv.dispatchRoomWebhook(msg)
		writeJSON(w, http.StatusCreated, msg)

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleChatMultipartUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+(2<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "expected multipart/form-data")
		return
	}

	var (
		roomID        int64
		sender        = "Me"
		body          string
		replyToID     *int64
		burnAfterRead bool
		fileRec       *FileItem
		dstPath       string
		gotFile       bool
	)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if dstPath != "" {
				_ = os.Remove(dstPath)
			}
			writeErr(w, http.StatusBadRequest, "upload interrupted or exceeds 200 MB limit")
			return
		}
		switch part.FormName() {
		case "room_id":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			roomID, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		case "reply_to_id":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			if v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && v > 0 {
				replyToID = &v
			}
		case "burn_after_read":
			b, _ := io.ReadAll(io.LimitReader(part, 16))
			burnAfterRead = strings.TrimSpace(string(b)) == "1" || strings.EqualFold(strings.TrimSpace(string(b)), "true")
		case "sender":
			b, _ := io.ReadAll(io.LimitReader(part, 128))
			sender = string(b)
		case "body":
			b, _ := io.ReadAll(io.LimitReader(part, 16384))
			body = string(b)
		case "file":
			if gotFile {
				_ = part.Close()
				continue
			}
			gotFile = true
			origName := filepath.Base(part.FileName())
			if origName == "." || origName == "/" || origName == "" {
				origName = "media.bin"
			}
			ext := strings.ToLower(filepath.Ext(origName))
			if len(ext) > 10 {
				ext = ""
			}
			randBuf := make([]byte, 16)
			if _, err := rand.Read(randBuf); err != nil {
				_ = part.Close()
				writeErr(w, http.StatusInternalServerError, "rng failed")
				return
			}
			stored := hex.EncodeToString(randBuf) + ext
			dstPath = filepath.Join(srv.store.uploadsDir, stored)
			dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
			if err != nil {
				_ = part.Close()
				writeErr(w, http.StatusInternalServerError, "could not save file")
				return
			}
			n, copyErr := io.Copy(dst, io.LimitReader(part, maxUploadBytes+1))
			_ = dst.Close()
			_ = part.Close()
			if copyErr != nil || n > maxUploadBytes {
				_ = os.Remove(dstPath)
				writeErr(w, http.StatusBadRequest, "file exceeds 200 MB limit")
				return
			}
			mimeType := "application/octet-stream"
			if rf, err := os.Open(dstPath); err == nil {
				sniff := make([]byte, 512)
				sn, _ := rf.Read(sniff)
				_ = rf.Close()
				if sn > 0 {
					mimeType = http.DetectContentType(sniff[:sn])
				}
			}
			// Preserve browser-reported MIME for common media types DetectContentType misses (e.g. mkv/m4a)
			if partCT := strings.TrimSpace(part.Header.Get("Content-Type")); partCT != "" && partCT != "application/octet-stream" && (mimeType == "application/octet-stream" || mimeType == "text/plain; charset=utf-8") {
				if strings.HasPrefix(partCT, "video/") || strings.HasPrefix(partCT, "audio/") || strings.HasPrefix(partCT, "image/") {
					mimeType = partCT
				}
			}
			rec, err := srv.store.addFileRecord(FileItem{
				OrigName:   origName,
				StoredName: stored,
				MimeType:   mimeType,
				SizeBytes:  n,
				EntityType: "chat",
				EntityID:   roomID,
			})
			if err != nil {
				_ = os.Remove(dstPath)
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			fileRec = &rec
			continue
		}
		_ = part.Close()
	}

	var fid *int64
	if fileRec != nil {
		id := fileRec.ID
		fid = &id
	}
	tok := authTokenFromCtx(r)
	if tok != nil && roomID > 0 && !tok.allowsRoom(roomID) {
		if fileRec != nil {
			_ = srv.store.deleteFile(fileRec.ID)
		}
		writeErr(w, http.StatusForbidden, "token not allowed in this room")
		return
	}
	var isBot bool
	var actorTok string
	if tok != nil {
		isBot = tok.IsBot
		actorTok = tok.Name
	}
	if isBot {
		body, _ = srv.store.redactKnownSecrets(body)
	}
	msg, err := srv.store.createChatMessageAttributed(roomID, sender, body, fid, replyToID, burnAfterRead, isBot, actorTok)
	if err != nil {
		if fileRec != nil {
			_ = srv.store.deleteFile(fileRec.ID)
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	srv.store.recordAgentAudit(tok, "chat_send", "chat_room", msg.RoomID)
	liveChat.publish(ChatEvent{Type: "message_created", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
	srv.enqueuePeerMessage(msg)
	srv.dispatchRoomWebhook(msg)
	writeJSON(w, http.StatusCreated, msg)
}

func (srv *Server) handleChatMessageByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/chat/messages/"), "/")
	parts := strings.Split(rest, "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	tok := authTokenFromCtx(r)
	if tok != nil && tok.AllowedRoomIDs != "" {
		if cur, err := srv.store.getChatMessage(id); err == nil && !tok.allowsRoom(cur.RoomID) {
			writeErr(w, http.StatusForbidden, "token not allowed in this room")
			return
		}
	}
	if len(parts) == 2 && parts[1] == "react" && r.Method == http.MethodPost {
		var body struct {
			Emoji string `json:"emoji"`
			Actor string `json:"actor"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		actor := strings.TrimSpace(body.Actor)
		if actor == "" {
			actor, _ = srv.store.getSetting("owner")
		}
		msg, err := srv.store.toggleChatReaction(id, 0, body.Emoji, actor)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		liveChat.publish(ChatEvent{Type: "message_updated", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
		writeJSON(w, http.StatusOK, msg)
		return
	}
	if len(parts) == 2 && parts[1] == "burn" && r.Method == http.MethodPost {
		roomID, err := srv.store.deleteChatMessage(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		liveChat.publish(ChatEvent{Type: "message_deleted", RoomID: roomID, ID: id})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	switch r.Method {
	case http.MethodPut:
		var body struct {
			Body   *string `json:"body"`
			Pinned *bool   `json:"pinned"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		msg, err := srv.store.updateChatMessage(id, body.Body, body.Pinned)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "chat_edit", "chat_message", id)
		liveChat.publish(ChatEvent{Type: "message_updated", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
		writeJSON(w, http.StatusOK, msg)
	case http.MethodDelete:
		roomID, err := srv.store.deleteChatMessage(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "chat_delete", "chat_message", id)
		liveChat.publish(ChatEvent{Type: "message_deleted", RoomID: roomID, ID: id})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
