package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"
)

// Room is one ephemeral pairing between a desktop CamMap tab and a
// phone. Everything about it lives in memory only: its photos are byte
// slices in this struct, and when the room dies they are gone.
type Room struct {
	ID        string
	Code      string
	Secret    string
	ExpiresAt time.Time

	mu              sync.Mutex
	photos          [][]byte
	bytesTotal      int64
	joinFailures    int
	desktopAttached bool
	dead            bool
	notify          chan struct{} // buffered 1: "something changed"
	done            chan struct{} // closed once when the room dies
}

// Store holds every live room. It is the only state in the service and
// it is never written anywhere.
type Store struct {
	mu    sync.Mutex
	rooms map[string]*Room
	ttl   time.Duration
	now   func() time.Time
}

// NewStore builds an empty store with the given room lifetime.
func NewStore(ttl time.Duration) *Store {
	return &Store{rooms: make(map[string]*Room), ttl: ttl, now: time.Now}
}

func randomToken() (string, error) {
	b := make([]byte, 32) // 256 bits, well past the 128 bit floor
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// Create opens a new room with a fresh id, secret, and a 6 digit code
// that is unique among live rooms.
func (s *Store) Create() (*Room, error) {
	id, err := randomToken()
	if err != nil {
		return nil, err
	}
	secret, err := randomToken()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var code string
	for {
		code, err = randomCode()
		if err != nil {
			return nil, err
		}
		taken := false
		for _, r := range s.rooms {
			if r.Code == code {
				taken = true
				break
			}
		}
		if !taken {
			break
		}
	}
	room := &Room{
		ID:        id,
		Code:      code,
		Secret:    secret,
		ExpiresAt: s.now().Add(s.ttl),
		notify:    make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
	s.rooms[id] = room
	diag.Info("room_opened",
		"room", roomTag(id),
		"expires_at", room.ExpiresAt.Format(time.RFC3339),
	)
	return room, nil
}

// Get returns the live room for an id. An expired room is closed on the
// spot and reported as missing.
func (s *Store) Get(id string) (*Room, bool) {
	s.mu.Lock()
	room, ok := s.rooms[id]
	s.mu.Unlock()
	if !ok {
		return nil, false
	}
	if s.expired(room) {
		s.Close(id, "expired")
		return nil, false
	}
	return room, true
}

// ByCode finds the live room carrying a 6 digit code, for the phone's
// code-only fallback join.
func (s *Store) ByCode(code string) (*Room, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rooms {
		if r.Code == code {
			if s.now().After(r.ExpiresAt) {
				continue
			}
			return r, true
		}
	}
	return nil, false
}

func (s *Store) expired(r *Room) bool {
	return s.now().After(r.ExpiresAt)
}

// Close kills a room now: it leaves the map, its stream ends, and its
// photos become unreachable. Reason is one of expired, deleted, locked.
func (s *Store) Close(id, reason string) bool {
	s.mu.Lock()
	room, ok := s.rooms[id]
	if ok {
		delete(s.rooms, id)
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	room.mu.Lock()
	if !room.dead {
		room.dead = true
		close(room.done)
	}
	count := len(room.photos)
	bytesTotal := room.bytesTotal
	room.mu.Unlock()
	diag.Info("room_closed",
		"room", roomTag(id),
		"reason", reason,
		"photos", count,
		"bytes", bytesTotal,
	)
	return true
}

// Sweep closes every expired room. The main loop runs it on a ticker.
func (s *Store) Sweep() {
	s.mu.Lock()
	var dead []string
	for id, r := range s.rooms {
		if s.expired(r) {
			dead = append(dead, id)
		}
	}
	s.mu.Unlock()
	for _, id := range dead {
		s.Close(id, "expired")
	}
}

// Count reports how many rooms are live, for /health.
func (s *Store) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rooms)
}

// ErrRoomDead is returned when an operation lands on a room that has
// already been closed.
var ErrRoomDead = errors.New("room is closed")

// AddPhoto stores one photo in the room and wakes the desktop stream.
// It returns the photo index, or an error if the room is full or dead.
func (r *Room) AddPhoto(data []byte, maxPhotos int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dead {
		return 0, ErrRoomDead
	}
	if len(r.photos) >= maxPhotos {
		return 0, errors.New("room photo cap reached")
	}
	r.photos = append(r.photos, data)
	r.bytesTotal += int64(len(data))
	r.signal()
	return len(r.photos) - 1, nil
}

// Photo returns the photo at index i, if it exists.
func (r *Room) Photo(i int) ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i < 0 || i >= len(r.photos) {
		return nil, false
	}
	return r.photos[i], true
}

// PhotoCount reports how many photos the room holds.
func (r *Room) PhotoCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.photos)
}

// signal wakes the desktop stream without ever blocking the caller.
func (r *Room) signal() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

// NoteJoinFailure records a wrong-code join attempt and reports
// whether the room has hit the failure cap and must die.
func (r *Room) NoteJoinFailure(maxFailures int) (failures int, locked bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.joinFailures++
	return r.joinFailures, r.joinFailures >= maxFailures
}

// AttachDesktop claims the room's single desktop stream slot.
func (r *Room) AttachDesktop() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dead || r.desktopAttached {
		return false
	}
	r.desktopAttached = true
	return true
}

// DetachDesktop frees the desktop stream slot.
func (r *Room) DetachDesktop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.desktopAttached = false
}

// DesktopAttached reports whether a desktop stream is connected.
func (r *Room) DesktopAttached() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.desktopAttached
}
