package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const portalVersion = "4.2.1"

//go:embed web/*
var webFS embed.FS

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envEnabled(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}

func main() {
	addr := flag.String("addr", envOr("PORTAL_ADDR", "127.0.0.1:8088"), "listen address")
	dbPath := flag.String("db", envOr("PORTAL_DB", "./portal.db"), "SQLite database path")
	hashMode := flag.Bool("hash-password", false, "print bcrypt hash of PORTAL_PASSWORD and exit")
	encUploads := flag.Bool("encrypt-uploads", false, "encrypt existing plaintext uploads in-place with PORTAL_VAULT_KEY and exit")
	migS3 := flag.Bool("migrate-uploads-s3", false, "encrypt & upload existing local uploads to S3/R2 and exit")
	delLocal := flag.Bool("delete-local", false, "with -migrate-uploads-s3, remove local copies after verified S3 upload")
	showVer := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVer {
		fmt.Println("portal " + portalVersion)
		return
	}

	if *migS3 {
		uploadsDir := filepath.Join(filepath.Dir(*dbPath), "uploads")
		up, skip, err := migrateUploadsToS3(uploadsDir, *delLocal)
		if err != nil {
			log.Fatalf("migrate-uploads-s3: %v", err)
		}
		fmt.Printf("migrate-uploads-s3: uploaded=%d skipped=%d\n", up, skip)
		return
	}

	if *encUploads {
		uploadsDir := filepath.Join(filepath.Dir(*dbPath), "uploads")
		enc, skip, err := encryptExistingUploads(uploadsDir)
		if err != nil {
			log.Fatalf("encrypt-uploads: %v", err)
		}
		fmt.Printf("encrypt-uploads: encrypted=%d skipped=%d\n", enc, skip)
		return
	}

	if *hashMode {
		pw := os.Getenv("PORTAL_PASSWORD")
		if pw == "" {
			log.Fatal("PORTAL_PASSWORD env var required with -hash-password")
		}
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(string(h))
		return
	}

	var envHash []byte
	if rawHash := strings.TrimSpace(os.Getenv("PORTAL_PASS_HASH")); rawHash != "" {
		envHash = []byte(rawHash)
	} else if pw := os.Getenv("PORTAL_PASSWORD"); pw != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			log.Fatalf("hash password: %v", err)
		}
		envHash = h
	} else {
		log.Fatal("set PORTAL_PASS_HASH or PORTAL_PASSWORD")
	}

	store, err := openStore(*dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer store.Close()

	if mbStr := strings.TrimSpace(os.Getenv("PORTAL_STORAGE_LIMIT_MB")); mbStr != "" {
		if mb, err := strconv.ParseInt(mbStr, 10, 64); err == nil && mb > 0 {
			store.storageLimitBytes = mb << 20
		}
	}
	if seedOwner := strings.TrimSpace(os.Getenv("PORTAL_OWNER")); seedOwner != "" {
		curOwner, _ := store.getSetting("owner")
		if strings.TrimSpace(curOwner) == "" || curOwner == "Me" {
			_ = store.setSetting("owner", seedOwner)
		}
	}

	signupURL := strings.TrimRight(strings.TrimSpace(os.Getenv("PORTAL_SIGNUP_URL")), "/")
	if !strings.HasPrefix(signupURL, "https://") && !strings.HasPrefix(signupURL, "http://") {
		signupURL = ""
	}
	srv := &Server{
		store:     store,
		startedAt: time.Now(),
		envHash:   envHash,
		publicURL: strings.TrimRight(strings.TrimSpace(os.Getenv("PORTAL_PUBLIC_URL")), "/"),
		signupURL: signupURL,
		failures:  map[string][]time.Time{},
	}

	// Background maintenance: daily backup, hourly auto-debet, expired session cleanup
	stopBg := make(chan struct{})
	go func() {
		store.processAutoDebets()
		ensureDailyBackup(store)
		ticker := time.NewTicker(1 * time.Hour)
		janitor := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		defer janitor.Stop()
		for {
			select {
			case <-janitor.C:
				store.purgeExpiredChatMessages()
				store.retryPeerOutbox(srv)
			case <-ticker.C:
				store.processAutoDebets()
				store.cleanupExpiredSessions()
				if ensureDailyBackup(store) && envEnabled("PORTAL_ENABLE_RCLONE") {
					if auto, _ := store.getSetting("rclone_auto_sync"); auto == "1" {
						go func() {
							if sum, err := store.runRcloneBackupSync(); err != nil {
								log.Printf("auto rclone sync failed: %v", err)
							} else {
								log.Printf("auto rclone sync: %s", sum)
							}
						}()
					}
				}
			case <-stopBg:
				return
			}
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/me", srv.handleMe)
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/auth/logout", srv.handleLogout)
	mux.HandleFunc("/api/auth/password", srv.requireSession(srv.handleChangePassword))

	mux.HandleFunc("/api/overview", srv.requireAuth(srv.handleOverview))
	mux.HandleFunc("/api/briefing", srv.requireAuth(srv.handleBriefing))
	mux.HandleFunc("/api/secrets", srv.requireAuth(srv.handleSecrets))
	mux.HandleFunc("/api/secrets/", srv.requireAuth(srv.handleSecretByHandle))
	mux.HandleFunc("/api/limits", srv.requireAuth(srv.handleLimits))
	mux.HandleFunc("/api/limits/five-hour", srv.requireAuth(srv.handleLimitFiveHour))
	mux.HandleFunc("/api/limits/weekly", srv.requireAuth(srv.handleLimitWeekly))
	mux.HandleFunc("/api/limits/config", srv.requireAuth(srv.handleLimitConfig))
	mux.HandleFunc("/api/clips", srv.requireScope("clips:read", "clips:write", srv.handleClips))
	mux.HandleFunc("/api/clips/", srv.requireScope("clips:read", "clips:write", srv.handleClipByID))
	mux.HandleFunc("/api/notes", srv.requireScope("notes:read", "notes:write", srv.handleNotes))
	mux.HandleFunc("/api/notes/", srv.requireScope("notes:read", "notes:write", srv.handleNoteByID))

	mux.HandleFunc("/api/people", srv.requireScope("people:read", "people:write", srv.handlePeople))
	mux.HandleFunc("/api/people/import-vcard", srv.requireScope("people:read", "people:write", srv.handlePeopleImportVCard))
	mux.HandleFunc("/api/people/", srv.requireScope("people:read", "people:write", srv.handlePersonByID))
	mux.HandleFunc("/api/contacts/", srv.requireScope("people:read", "people:write", srv.handleSimpleDelete("/api/contacts/", store.deletePersonContact)))
	mux.HandleFunc("/api/relationships/", srv.requireScope("people:read", "people:write", srv.handleSimpleDelete("/api/relationships/", store.deleteRelationship)))
	mux.HandleFunc("/api/interactions/", srv.requireScope("people:read", "people:write", srv.handleInteractionByID))
	mux.HandleFunc("/api/gifts/", srv.requireScope("people:read", "people:write", srv.handleGiftByID))
	mux.HandleFunc("/api/debts", srv.requireScope("money:read", "money:write", srv.handleDebts))
	mux.HandleFunc("/api/debts/", srv.requireScope("money:read", "money:write", srv.handleDebtByID))
	mux.HandleFunc("/api/money", srv.requireScope("money:read", "money:write", srv.handleMoney))
	mux.HandleFunc("/api/money/quick", srv.requireScope("money:read", "money:write", srv.handleMoneyQuick))
	mux.HandleFunc("/api/money/summary", srv.requireScope("money:read", "money:write", srv.handleMoneySummary))
	mux.HandleFunc("/api/money/export.csv", srv.requireScope("money:read", "money:write", srv.handleMoneyCSV))
	mux.HandleFunc("/api/money/", srv.requireScope("money:read", "money:write", srv.handleMoneyByID))
	mux.HandleFunc("/api/tokens", srv.requireSession(srv.handleTokens))
	mux.HandleFunc("/api/tokens/audit", srv.requireSession(srv.handleTokenAudit))
	mux.HandleFunc("/api/tokens/", srv.requireSession(srv.handleTokenByID))
	mux.HandleFunc("/api/qr", srv.requireAuth(srv.handleQRCodes))
	mux.HandleFunc("/api/qr/render", srv.requireAuth(srv.handleQRRender))
	mux.HandleFunc("/api/qr/", srv.requireAuth(srv.handleQRByID))
	mux.HandleFunc("/api/subscriptions", srv.requireAuth(srv.handleSubscriptions))
	mux.HandleFunc("/api/subscriptions/", srv.requireAuth(srv.handleSubscriptionByID))
	mux.HandleFunc("/api/bookmarks", srv.requireAuth(srv.handleBookmarks))
	mux.HandleFunc("/api/bookmarks/fetch-meta", srv.requireAuth(srv.handleBookmarkFetchMeta))
	mux.HandleFunc("/api/bookmarks/", srv.requireAuth(srv.handleBookmarkByID))
	mux.HandleFunc("/api/calendar", srv.requireAuth(srv.handleCalendar))
	mux.HandleFunc("/api/backups/rclone/status", srv.requireSession(srv.handleRcloneStatus))
	mux.HandleFunc("/api/backups/rclone/sync", srv.requireAuth(srv.handleRcloneSync))
	mux.HandleFunc("/api/dates/", srv.requireAuth(srv.handleSimpleDelete("/api/dates/", store.deleteImportantDate)))

	mux.HandleFunc("/api/tasks", srv.requireScope("tasks:read", "tasks:write", srv.handleTasks))
	mux.HandleFunc("/api/tasks/", srv.requireScope("tasks:read", "tasks:write", srv.handleTaskByID))
	mux.HandleFunc("/api/task-shares/", srv.requireScope("tasks:read", "tasks:write", srv.handleTaskShareRevoke))
	mux.HandleFunc("/api/item-shares", srv.requireAuth(srv.handleItemShares))
	mux.HandleFunc("/api/item-shares/", srv.requireAuth(srv.handleItemShareByID))
	mux.HandleFunc("/api/habits", srv.requireAuth(srv.handleHabits))
	mux.HandleFunc("/api/habits/", srv.requireAuth(srv.handleHabitByID))

	mux.HandleFunc("/api/files", srv.requireAuth(srv.handleFiles))
	mux.HandleFunc("/api/files/", srv.requireAuth(srv.handleFileByID))

	mux.HandleFunc("/api/chat/stream", srv.requireScope("chat:read", "chat:read", srv.handleChatStream))
	mux.HandleFunc("/api/chat/rooms", srv.requireScope("chat:read", "chat:write", srv.handleChatRooms))
	mux.HandleFunc("/api/chat/rooms/", srv.requireAuth(srv.handleChatRoomShares))
	mux.HandleFunc("/api/chat/ice", srv.requireScope("chat:read", "chat:read", srv.handleChatICE))
	mux.HandleFunc("/api/chat/shares/", srv.requireScope("chat:read", "chat:write", srv.handleChatShareRevoke))
	mux.HandleFunc("/api/chat/messages", srv.requireScope("chat:read", "chat:write", srv.handleChatMessages))
	mux.HandleFunc("/api/chat/messages/", srv.requireScope("chat:read", "chat:write", srv.handleChatMessageByID))

	// Public room-scoped guest endpoints (strictly isolated by share token)
	mux.HandleFunc("/api/friend-invites", srv.requireAuth(srv.handleFriendInvites))
	mux.HandleFunc("/api/friend-invites/", srv.requireAuth(srv.handleFriendInviteByID))
	mux.HandleFunc("/api/file-shares/", srv.requireAuth(srv.handleFileShareRevoke))
	mux.HandleFunc("/api/wishlist", srv.requireAuth(srv.handleWishlist))
	mux.HandleFunc("/api/wishlist/", srv.requireAuth(srv.handleWishlistByID))
	mux.HandleFunc("/api/card-shares", srv.requireAuth(srv.handleCardShares))
	mux.HandleFunc("/api/card-shares/", srv.requireAuth(srv.handleCardShareByID))
	mux.HandleFunc("/api/drop-boxes", srv.requireAuth(srv.handleDropBoxes))
	mux.HandleFunc("/api/drop-boxes/", srv.requireAuth(srv.handleDropBoxByID))
	mux.HandleFunc("/api/peers", srv.requireAuth(srv.handlePeers))
	mux.HandleFunc("/api/peers/", srv.requireAuth(srv.handlePeerByID))
	mux.HandleFunc("/api/push/public-key", srv.requireAuth(srv.handlePushPublicKey))
	mux.HandleFunc("/api/push/subscribe", srv.requireAuth(srv.handlePushSubscribe))
	mux.HandleFunc("/api/push/test", srv.requireAuth(srv.handlePushTest))
	mux.HandleFunc("/r/", srv.handlePublicChatPage)
	mux.HandleFunc("/api/public/chat/", srv.handlePublicChatAPI)

	mux.HandleFunc("/api/search", srv.requireAuth(srv.handleSearch))
	mux.HandleFunc("/api/settings", srv.requireAuth(srv.handleSettings))
	mux.HandleFunc("/api/exit-vpn", srv.requireAuth(srv.handleExitVPN))
	mux.HandleFunc("/api/health", srv.requireAuth(srv.handleHealth))
	mux.HandleFunc("/api/backups", srv.requireAuth(srv.handleBackups))
	mux.HandleFunc("/api/backups/", srv.requireAuth(srv.handleBackupDownload))
	mux.HandleFunc("/api/export", srv.requireAuth(srv.handleExport))

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	fileSrv := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p != "/" && !strings.Contains(p, ".") && !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/r/") {
			if data, err := fs.ReadFile(sub, "index.html"); err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache, must-revalidate")
				_, _ = w.Write(data)
				return
			}
		}
		fileSrv.ServeHTTP(w, r)
	})

	httpSrv := &http.Server{
		Addr:         *addr,
		Handler:      securityHeaders(mux),
		ReadTimeout:  5 * time.Minute,
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  60 * time.Second,
	}

	// Graceful shutdown so SQLite WAL closes cleanly
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		close(stopBg)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}()

	log.Printf("portal v%s listening on http://%s (db=%s)", portalVersion, *addr, *dbPath)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func ensureDailyBackup(store *Store) bool {
	todayPrefix := "portal-" + time.Now().Format("20060102")
	list, err := store.listBackups()
	if err != nil {
		return false
	}
	for _, b := range list {
		if strings.HasPrefix(b.Name, todayPrefix) {
			return false
		}
	}
	if info, err := store.createBackup(14); err != nil {
		log.Printf("daily backup failed: %v", err)
		return false
	} else {
		log.Printf("daily backup created: %s (%d bytes)", info.Name, info.SizeBytes)
		return true
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		isPublic := strings.HasPrefix(p, "/r/") || strings.HasPrefix(p, "/api/public/chat/")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(p, "/api/public/chat/f/") && strings.HasSuffix(p, "/raw") {
			// Allow same-origin PDF iframe embedding in share_file.html
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		} else {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		if isPublic {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
			w.Header().Set("Referrer-Policy", "no-referrer")
		} else {
			w.Header().Set("Referrer-Policy", "same-origin")
		}
		if p == "/" || p == "/index.html" || p == "/app.js" || p == "/style.css" || p == "/sw.js" || p == "/webrtc.js" || p == "/r/webrtc.js" {
			// Ensure browsers, PWAs, and Android WebView always fetch fresh app shell after upgrades.
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		}
		next.ServeHTTP(w, r)
	})
}
