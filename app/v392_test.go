package main

import (
	"testing"
)

func TestArchivedRoomUnreadCount(t *testing.T) {
	srv, _ := newTestServer(t, "pass123")
	_ = srv.store.setSetting("owner", "Alice")
	rm, err := srv.store.createChatRoom("Old Project")
	if err != nil {
		t.Fatalf("createChatRoom: %v", err)
	}
	arch := true
	if _, err := srv.store.updateChatRoomBG(rm.ID, nil, false, nil, nil, &arch); err != nil {
		t.Fatalf("archive room: %v", err)
	}
	m1, _ := srv.store.createChatMessageFull(rm.ID, "Bob", "first", nil, nil, false)
	// Alice reads up to m1
	srv.store.setRoomReadDB(rm.ID, "Alice", m1.ID)
	// Alice posts m2 (should NOT count as unread for Alice)
	_, _ = srv.store.createChatMessageFull(rm.ID, "Alice", "reply", nil, nil, false)
	// Bob posts m3 (MUST count as 1 unread for Alice)
	_, _ = srv.store.createChatMessageFull(rm.ID, "Bob", "ping in archive", nil, nil, false)

	rooms, err := srv.store.listChatRooms()
	if err != nil {
		t.Fatalf("listChatRooms: %v", err)
	}
	var found *ChatRoom
	for i := range rooms {
		if rooms[i].ID == rm.ID {
			found = &rooms[i]
			break
		}
	}
	if found == nil || !found.Archived || found.UnreadCount != 1 {
		t.Fatalf("expected archived room with unread_count=1, got %+v", found)
	}
}
