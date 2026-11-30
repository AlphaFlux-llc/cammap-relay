package main

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"
)

// Config carries every limit the service enforces, in one place, so
// the caps are config and not scattered numbers.
type Config struct {
	RoomTTL         time.Duration // room lifetime from creation
	MaxPhotoBytes   int64         // one photo, at most
	MaxPhotos       int           // per room
	MaxJoinFailures int           // wrong codes before a room locks and dies
	CreatePerMinute int           // room creations per source IP
	JoinPerMinute   int           // code-only joins per source IP
}

// DefaultConfig is the production shape David approved.
func DefaultConfig() Config {
	return Config{
		RoomTTL:         5 * time.Minute,
		MaxPhotoBytes:   1 << 20, // 1 MB
		MaxPhotos:       24,
		MaxJoinFailures: 10,
		CreatePerMinute: 10,
		JoinPerMinute:   10,
	}
}

// Server wires the store, the limiter, and the HTTP routes together.
type Server struct {
	cfg     Config
	store   *Store
	create  *Limiter
	joinLim *Limiter
	mux     *http.ServeMux
}

// NewServer builds the service with all routes registered.
func NewServer(cfg Config) *Server {
	s := &Server{
		cfg:     cfg,
		store:   NewStore(cfg.RoomTTL),
		create:  NewLimiter(cfg.CreatePerMinute, time.Minute),
		joinLim: NewLimiter(cfg.JoinPerMinute, time.Minute),
		mux:     http.NewServeMux(),
	}
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("POST /rooms", s.handleCreateRoom)
	s.mux.HandleFunc("POST /join-code", s.handleJoinByCode)
	s.mux.HandleFunc("GET /rooms/{id}", s.handleStatus)
	s.mux.HandleFunc("POST /rooms/{id}/join", s.handleJoin)
	s.mux.HandleFunc("POST /rooms/{id}/photos", s.handlePhoto)
	s.mux.HandleFunc("GET /rooms/{id}/events", s.handleEvents)
	s.mux.HandleFunc("DELETE /rooms/{id}", s.handleDelete)
	return s
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

// SweepExpired closes rooms past their expiry. Called on a ticker.
func (s *Server) SweepExpired() { s.store.Sweep() }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// handleHealth answers with the service name, version, and live room
// count. Nothing else is ever exposed here.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"service": ServiceName,
		"version": Version,
		"rooms":   s.store.Count(),
	})
}

// handleCreateRoom opens a room. The secret is returned exactly once,
// here; the service keeps it only in memory to check the desktop side.
func (s *Server) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	if !s.create.Allow(clientIP(r)) {
		diag.Warn("rate_limited", "action", "create_room")
		writeErr(w, http.StatusTooManyRequests, "too many rooms created; wait a minute")
		return
	}
	room, err := s.store.Create()
	if err != nil {
		diag.Error("room_create_failed", "err", err.Error())
		writeErr(w, http.StatusInternalServerError, "could not create room")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"room_id":    room.ID,
		"code":       room.Code,
		"secret":     room.Secret,
		"expires_at": room.ExpiresAt.Format(time.RFC3339),
	})
}

// roomFromRequest resolves the {id} path value to a live room or
// writes the 404 itself.
func (s *Server) roomFromRequest(w http.ResponseWriter, r *http.Request) (*Room, bool) {
	room, ok := s.store.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "room not found")
		return nil, false
	}
	return room, true
}

func secretOK(room *Room, r *http.Request) bool {
	got := r.Header.Get("X-Room-Secret")
	return subtle.ConstantTimeCompare([]byte(got), []byte(room.Secret)) == 1
}

func codeOK(room *Room, code string) bool {
	return subtle.ConstantTimeCompare([]byte(code), []byte(room.Code)) == 1
}

// joinBody is the shape of a join request.
type joinBody struct {
	Code string `json:"code"`
}

// readJoinCode pulls the pairing code from the X-Room-Code header or
// a small JSON body, whichever the caller used.
func readJoinCode(r *http.Request) string {
	if h := r.Header.Get("X-Room-Code"); h != "" {
		return h
	}
	var b joinBody
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b)
	}
	return b.Code
}

// checkJoin validates a pairing attempt against a room. A wrong code
// is counted; at the cap the room locks and dies.
func (s *Server) checkJoin(w http.ResponseWriter, r *http.Request, room *Room) bool {
	code := readJoinCode(r)
	if code == "" || !codeOK(room, code) {
		failures, locked := room.NoteJoinFailure(s.cfg.MaxJoinFailures)
		diag.Warn("join_refused", "room", roomTag(room.ID), "failures", failures)
		if locked {
			diag.Warn("room_locked", "room", roomTag(room.ID))
			s.store.Close(room.ID, "locked")
		}
		writeErr(w, http.StatusForbidden, "wrong code")
		return false
	}
	return true
}

// handleJoin validates the phone's pairing with a room by id.
func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	room, ok := s.roomFromRequest(w, r)
	if !ok {
		return
	}
	if !s.checkJoin(w, r, room) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"room_id":    room.ID,
		"expires_at": room.ExpiresAt.Format(time.RFC3339),
		"photos":     room.PhotoCount(),
	})
}

// handleJoinByCode is the fallback: the phone knows only the 6 digit
// code and learns the room id from it.
func (s *Server) handleJoinByCode(w http.ResponseWriter, r *http.Request) {
	if !s.joinLim.Allow(clientIP(r)) {
		diag.Warn("rate_limited", "action", "join_by_code")
		writeErr(w, http.StatusTooManyRequests, "too many join attempts; wait a minute")
		return
	}
	code := readJoinCode(r)
	if code == "" {
		writeErr(w, http.StatusBadRequest, "code required")
		return
	}
	room, ok := s.store.ByCode(code)
	if !ok {
		diag.Warn("join_by_code_refused")
		writeErr(w, http.StatusNotFound, "no live room with that code")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"room_id":    room.ID,
		"expires_at": room.ExpiresAt.Format(time.RFC3339),
		"photos":     room.PhotoCount(),
	})
}

// handleStatus is the tiny pairing check: either the code or the
// secret proves the caller belongs to the room.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	room, ok := s.roomFromRequest(w, r)
	if !ok {
		return
	}
	if code := r.Header.Get("X-Room-Code"); code != "" {
		if !codeOK(room, code) {
			writeErr(w, http.StatusForbidden, "wrong code")
			return
		}
	} else if !secretOK(room, r) {
		writeErr(w, http.StatusForbidden, "code or secret required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"room_id":           room.ID,
		"expires_at":        room.ExpiresAt.Format(time.RFC3339),
		"photos":            room.PhotoCount(),
		"desktop_connected": room.DesktopAttached(),
	})
}

// handlePhoto takes one JPEG from the phone and holds it in the room,
// then pushes it to the desktop stream if one is connected.
func (s *Server) handlePhoto(w http.ResponseWriter, r *http.Request) {
	room, ok := s.roomFromRequest(w, r)
	if !ok {
		return
	}
	code := r.Header.Get("X-Room-Code")
	if code == "" || !codeOK(room, code) {
		diag.Warn("photo_refused", "room", roomTag(room.ID), "reason", "wrong_code")
		writeErr(w, http.StatusForbidden, "wrong code")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "image/jpeg" {
		writeErr(w, http.StatusUnsupportedMediaType, "Content-Type must be image/jpeg")
		return
	}
	body := http.MaxBytesReader(w, r.Body, s.cfg.MaxPhotoBytes)
	data, err := io.ReadAll(body)
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "photo too large")
		return
	}
	if len(data) < 3 || data[0] != 0xFF || data[1] != 0xD8 || data[2] != 0xFF {
		writeErr(w, http.StatusUnsupportedMediaType, "body is not a JPEG")
		return
	}
	index, err := room.AddPhoto(data, s.cfg.MaxPhotos)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"index":  index,
		"size":   len(data),
		"photos": room.PhotoCount(),
	})
}

// handleEvents is the desktop's Server-Sent Events stream. Photos
// already held are replayed first, in order; new ones follow live.
// One stream per room: a second connect while one is live gets a 409.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	room, ok := s.roomFromRequest(w, r)
	if !ok {
		return
	}
	if !secretOK(room, r) {
		diag.Warn("events_refused", "room", roomTag(room.ID), "reason", "wrong_secret")
		writeErr(w, http.StatusForbidden, "wrong secret")
		return
	}
	if !room.AttachDesktop() {
		writeErr(w, http.StatusConflict, "a desktop is already connected")
		return
	}
	defer room.DetachDesktop()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(event string, payload any) bool {
		raw, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !send("ready", map[string]any{
		"room_id":    room.ID,
		"expires_at": room.ExpiresAt.Format(time.RFC3339),
		"photos":     room.PhotoCount(),
	}) {
		return
	}

	sent := 0
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		// Drain every photo the desktop has not seen yet, in order.
		for {
			data, ok := room.Photo(sent)
			if !ok {
				break
			}
			payload := map[string]any{
				"index": sent,
				"size":  len(data),
				"data":  "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data),
			}
			if !send("photo", payload) {
				return
			}
			sent++
		}
		select {
		case <-room.notify:
			// Loop back and drain.
		case <-room.done:
			_ = send("closed", map[string]any{"room_id": room.ID})
			return
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// handleDelete closes the room now. Only the desktop's secret can.
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	room, ok := s.roomFromRequest(w, r)
	if !ok {
		return
	}
	if !secretOK(room, r) {
		diag.Warn("delete_refused", "room", roomTag(room.ID), "reason", "wrong_secret")
		writeErr(w, http.StatusForbidden, "wrong secret")
		return
	}
	s.store.Close(room.ID, "deleted")
	w.WriteHeader(http.StatusNoContent)
}
