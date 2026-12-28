package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestChatRoomsMessagesAndMedia(t *testing.T) {
	srv, _ := newTestServer(t, "testpass")

	// Default General room exists automatically
	rooms, err := srv.store.listChatRooms()
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 || rooms[0].Name != "General" {
		t.Fatalf("expected default General room, got %+v", rooms)
	}
	genID := rooms[0].ID

	// Create second room via HTTP
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/rooms", strings.NewReader(`{"name":"Media"}`))
	srv.handleChatRooms(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create room status=%d body=%s", rr.Code, rr.Body.String())
	}
	var mediaRoom ChatRoom
	if err := json.Unmarshal(rr.Body.Bytes(), &mediaRoom); err != nil {
		t.Fatal(err)
	}

	// Send text message via JSON
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/messages", strings.NewReader(`{"room_id":`+strconv.FormatInt(genID, 10)+`,"sender":"A15 5G","body":"hello relay"}`))
	srv.handleChatMessages(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("send text status=%d body=%s", rr.Code, rr.Body.String())
	}
	var textMsg ChatMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &textMsg)
	if textMsg.Sender != "A15 5G" || textMsg.Body != "hello relay" {
		t.Fatalf("unexpected msg: %+v", textMsg)
	}

	// Upload PNG image via multipart chat message
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("room_id", strconv.FormatInt(mediaRoom.ID, 10))
	_ = mw.WriteField("sender", "dhany-1406")
	_ = mw.WriteField("body", "screenshot")
	fw, _ := mw.CreateFormFile("file", "snap.png")
	// Minimal PNG magic header
	_, _ = fw.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0})
	_ = mw.Close()

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/messages", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	srv.handleChatMessages(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("upload image status=%d body=%s", rr.Code, rr.Body.String())
	}
	var imgMsg ChatMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &imgMsg)
	if imgMsg.File == nil || !strings.HasPrefix(imgMsg.File.MimeType, "image/png") {
		t.Fatalf("expected image/png attachment, got %+v", imgMsg.File)
	}
	storedRec, err := srv.store.getFile(imgMsg.File.ID)
	if err != nil {
		t.Fatal(err)
	}
	diskPath := filepath.Join(srv.store.uploadsDir, storedRec.StoredName)
	if _, err := os.Stat(diskPath); err != nil {
		t.Fatalf("expected uploaded file on disk at %s: %v", diskPath, err)
	}

	// Pin message
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/chat/messages/"+strconv.FormatInt(textMsg.ID, 10), strings.NewReader(`{"pinned":true}`))
	srv.handleChatMessageByID(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("pin status=%d", rr.Code)
	}
	pinnedMsgs, err := srv.store.listChatMessages(genID, "", true, 0, 10)
	if err != nil || len(pinnedMsgs) != 1 || pinnedMsgs[0].ID != textMsg.ID {
		t.Fatalf("expected 1 pinned msg, got %+v err=%v", pinnedMsgs, err)
	}

	// Delete media message removes disk file too
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/chat/messages/"+strconv.FormatInt(imgMsg.ID, 10), nil)
	srv.handleChatMessageByID(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete msg status=%d", rr.Code)
	}
	if _, err := os.Stat(diskPath); !os.IsNotExist(err) {
		t.Fatalf("expected disk file deleted after message delete, got err=%v", err)
	}

	// Verify SSE endpoint flushes header and closes cleanly on context cancel
	// (check chatBroker fan-out directly)
	ch := liveChat.subscribe()
	defer liveChat.unsubscribe(ch)
	liveChat.publish(ChatEvent{Type: "message_created", RoomID: genID, ID: 999})
	select {
	case data := <-ch:
		if !bytes.Contains(data, []byte(`"message_created"`)) {
			t.Fatalf("unexpected SSE payload: %s", string(data))
		}
	default:
		t.Fatal("expected SSE event delivered to subscriber")
	}

	// Cannot delete last remaining room
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/chat/rooms/"+strconv.FormatInt(mediaRoom.ID, 10), nil)
	srv.handleChatRoomByID(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete Media room status=%d", rr.Code)
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/chat/rooms/"+strconv.FormatInt(genID, 10), nil)
	srv.handleChatRoomByID(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting last room, got %d", rr.Code)
	}
	_ = io.Discard
}
