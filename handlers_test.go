package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testConfig() Config {
	cfg := DefaultConfig()
	cfg.CreatePerMinute = 1000
	cfg.JoinPerMinute = 1000
	return cfg
}

func startTestServer(t *testing.T, cfg Config) (*Server, string) {
	t.Helper()
	srv := NewServer(cfg)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts.URL
}

type roomCreated struct {
	RoomID    string `json:"room_id"`
	Code      string `json:"code"`
	Secret    string `json:"secret"`
	ExpiresAt string `json:"expires_at"`
}

func createRoom(t *testing.T, base string) roomCreated {
	t.Helper()
	resp, err := http.Post(base+"/rooms", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create room: status %d", resp.StatusCode)
	}
	var rc roomCreated
	if err := json.NewDecoder(resp.Body).Decode(&rc); err != nil {
		t.Fatal(err)
	}
	return rc
}

func realJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{200, 40, 40, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func postPhoto(t *testing.T, base string, rc roomCreated, code string, data []byte, contentType string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("POST", base+"/rooms/"+rc.RoomID+"/photos", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Room-Code", code)
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func join(t *testing.T, base string, rc roomCreated, code string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("POST", base+"/rooms/"+rc.RoomID+"/join", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Room-Code", code)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestCreateRoomShape(t *testing.T) {
	_, base := startTestServer(t, testConfig())
	rc := createRoom(t, base)
	if len(rc.RoomID) < 22 { // 128 bits base64url is 22 chars; we issue 256 bits
		t.Fatalf("room id too short: %q", rc.RoomID)
	}
	if len(rc.Code) != 6 {
		t.Fatalf("code not 6 digits: %q", rc.Code)
	}
	for _, c := range rc.Code {
		if c < '0' || c > '9' {
			t.Fatalf("code has a non-digit: %q", rc.Code)
		}
	}
	if rc.Secret == "" || rc.Secret == rc.RoomID {
		t.Fatal("secret missing or equal to id")
	}
	exp, err := time.Parse(time.RFC3339, rc.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(exp) < 4*time.Minute || time.Until(exp) > 6*time.Minute {
		t.Fatalf("expiry not about 5 minutes out: %v", time.Until(exp))
	}
}

func TestJoinWrongCodeLocksRoom(t *testing.T) {
	cfg := testConfig()
	cfg.MaxJoinFailures = 3
	_, base := startTestServer(t, cfg)
	rc := createRoom(t, base)
	for i := 0; i < 3; i++ {
		resp := join(t, base, rc, "000000-wrong"[0:6])
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("wrong join %d: status %d", i, resp.StatusCode)
		}
	}
	// Room locked and died: even the right code now gets a 404.
	resp := join(t, base, rc, rc.Code)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("locked room join: status %d, want 404", resp.StatusCode)
	}
}

func TestJoinByCode(t *testing.T) {
	_, base := startTestServer(t, testConfig())
	rc := createRoom(t, base)
	body := fmt.Sprintf(`{"code":%q}`, rc.Code)
	resp, err := http.Post(base+"/join-code", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join by code: status %d", resp.StatusCode)
	}
	var out struct {
		RoomID string `json:"room_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.RoomID != rc.RoomID {
		t.Fatalf("join by code returned %q, want %q", out.RoomID, rc.RoomID)
	}
	resp2, err := http.Post(base+"/join-code", "application/json", strings.NewReader(`{"code":"999999"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("join by wrong code: status %d, want 404", resp2.StatusCode)
	}
}

func TestPhotoGuards(t *testing.T) {
	cfg := testConfig()
	cfg.MaxPhotoBytes = 4096
	_, base := startTestServer(t, cfg)
	rc := createRoom(t, base)
	jpg := realJPEG(t)

	resp := postPhoto(t, base, rc, "000000", jpg, "image/jpeg")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong code photo: %d, want 403", resp.StatusCode)
	}
	resp = postPhoto(t, base, rc, rc.Code, jpg, "image/png")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type: %d, want 415", resp.StatusCode)
	}
	resp = postPhoto(t, base, rc, rc.Code, []byte("not a jpeg at all"), "image/jpeg")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("bad magic: %d, want 415", resp.StatusCode)
	}
	big := append([]byte{0xFF, 0xD8, 0xFF}, make([]byte, 8192)...)
	resp = postPhoto(t, base, rc, rc.Code, big, "image/jpeg")
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize: %d, want 413", resp.StatusCode)
	}
	resp = postPhoto(t, base, rc, rc.Code, jpg, "image/jpeg")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("good photo: %d, want 201", resp.StatusCode)
	}
}

func TestPhotoCap(t *testing.T) {
	cfg := testConfig()
	cfg.MaxPhotos = 2
	_, base := startTestServer(t, cfg)
	rc := createRoom(t, base)
	jpg := realJPEG(t)
	for i := 0; i < 2; i++ {
		resp := postPhoto(t, base, rc, rc.Code, jpg, "image/jpeg")
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("photo %d: %d", i, resp.StatusCode)
		}
	}
	resp := postPhoto(t, base, rc, rc.Code, jpg, "image/jpeg")
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("over cap: %d, want 409", resp.StatusCode)
	}
}

// sseEvent is one parsed Server-Sent Event.
type sseEvent struct {
	Event string
	Data  string
}

// eventStream owns the single reader goroutine for one SSE stream, so
// events are never split between competing readers.
type eventStream struct {
	resp *http.Response
	ch   chan sseEvent
}

func openEventStream(t *testing.T, base string, rc roomCreated, secret string) *eventStream {
	t.Helper()
	req, err := http.NewRequest("GET", base+"/rooms/"+rc.RoomID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Room-Secret", secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	es := &eventStream{resp: resp, ch: make(chan sseEvent, 64)}
	go func() {
		defer close(es.ch)
		reader := bufio.NewReader(resp.Body)
		var ev sseEvent
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.Event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.Data = strings.TrimPrefix(line, "data: ")
			case line == "":
				if ev.Event != "" {
					es.ch <- ev
				}
				ev = sseEvent{}
			}
		}
	}()
	t.Cleanup(func() { resp.Body.Close() })
	return es
}

func nextEvents(t *testing.T, es *eventStream, n int, timeout time.Duration) []sseEvent {
	t.Helper()
	var out []sseEvent
	deadline := time.After(timeout)
	for len(out) < n {
		select {
		case ev, ok := <-es.ch:
			if !ok {
				return out
			}
			out = append(out, ev)
		case <-deadline:
			return out
		}
	}
	return out
}

func TestEventsReplayAndLive(t *testing.T) {
	_, base := startTestServer(t, testConfig())
	rc := createRoom(t, base)
	jpg := realJPEG(t)

	// Photo posted before the desktop connects is held and replayed.
	resp := postPhoto(t, base, rc, rc.Code, jpg, "image/jpeg")
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("held photo: %d", resp.StatusCode)
	}

	stream := openEventStream(t, base, rc, rc.Secret)
	if stream.resp.StatusCode != http.StatusOK {
		t.Fatalf("events: %d", stream.resp.StatusCode)
	}
	events := nextEvents(t, stream, 2, 3*time.Second)
	if len(events) != 2 || events[0].Event != "ready" || events[1].Event != "photo" {
		t.Fatalf("replay events: %+v", events)
	}
	var photo struct {
		Index int    `json:"index"`
		Size  int    `json:"size"`
		Data  string `json:"data"`
	}
	if err := json.Unmarshal([]byte(events[1].Data), &photo); err != nil {
		t.Fatal(err)
	}
	if photo.Size != len(jpg) {
		t.Fatalf("photo size %d, want %d", photo.Size, len(jpg))
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(photo.Data, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, jpg) {
		t.Fatal("photo bytes changed in transit")
	}

	// A second photo posted live arrives on the same stream.
	resp = postPhoto(t, base, rc, rc.Code, jpg, "image/jpeg")
	resp.Body.Close()
	events = nextEvents(t, stream, 1, 3*time.Second)
	if len(events) != 1 || events[0].Event != "photo" {
		t.Fatalf("live events: %+v", events)
	}
}

// openEvents makes a raw events request for status-only checks.
func openEvents(t *testing.T, base string, rc roomCreated, secret string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("GET", base+"/rooms/"+rc.RoomID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Room-Secret", secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestEventsWrongSecretAndSecondStream(t *testing.T) {
	_, base := startTestServer(t, testConfig())
	rc := createRoom(t, base)

	bad := openEvents(t, base, rc, "wrong-secret")
	bad.Body.Close()
	if bad.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong secret: %d, want 403", bad.StatusCode)
	}
	first := openEventStream(t, base, rc, rc.Secret)
	if first.resp.StatusCode != http.StatusOK {
		t.Fatalf("first stream: %d", first.resp.StatusCode)
	}
	_ = nextEvents(t, first, 1, 3*time.Second) // ready
	second := openEvents(t, base, rc, rc.Secret)
	second.Body.Close()
	if second.StatusCode != http.StatusConflict {
		t.Fatalf("second stream: %d, want 409", second.StatusCode)
	}
}

func TestDeleteRoom(t *testing.T) {
	_, base := startTestServer(t, testConfig())
	rc := createRoom(t, base)

	req, _ := http.NewRequest("DELETE", base+"/rooms/"+rc.RoomID, nil)
	req.Header.Set("X-Room-Secret", "nope")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("delete wrong secret: %d, want 403", resp.StatusCode)
	}

	req, _ = http.NewRequest("DELETE", base+"/rooms/"+rc.RoomID, nil)
	req.Header.Set("X-Room-Secret", rc.Secret)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d, want 204", resp.StatusCode)
	}

	// After the delete, the room is gone everywhere.
	resp2 := join(t, base, rc, rc.Code)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("join after delete: %d, want 404", resp2.StatusCode)
	}
	gone := openEvents(t, base, rc, rc.Secret)
	gone.Body.Close()
	if gone.StatusCode != http.StatusNotFound {
		t.Fatalf("events after delete: %d, want 404", gone.StatusCode)
	}
	body := fmt.Sprintf(`{"code":%q}`, rc.Code)
	resp3, err := http.Post(base+"/join-code", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusNotFound {
		t.Fatalf("join-code after delete: %d, want 404", resp3.StatusCode)
	}
}

func TestHealthCountsRooms(t *testing.T) {
	_, base := startTestServer(t, testConfig())
	get := func() map[string]any {
		resp, err := http.Get(base + "/health")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	h := get()
	if h["service"] != ServiceName || h["version"] != Version {
		t.Fatalf("health identity: %+v", h)
	}
	if h["rooms"].(float64) != 0 {
		t.Fatalf("health rooms: %+v", h)
	}
	rc := createRoom(t, base)
	if get()["rooms"].(float64) != 1 {
		t.Fatal("health did not count the room")
	}
	req, _ := http.NewRequest("DELETE", base+"/rooms/"+rc.RoomID, nil)
	req.Header.Set("X-Room-Secret", rc.Secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if get()["rooms"].(float64) != 0 {
		t.Fatal("health still counts the closed room")
	}
}

func TestRoomExpiry(t *testing.T) {
	cfg := testConfig()
	cfg.RoomTTL = 60 * time.Millisecond
	srv, base := startTestServer(t, cfg)
	rc := createRoom(t, base)
	time.Sleep(120 * time.Millisecond)
	srv.SweepExpired()
	resp := join(t, base, rc, rc.Code)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired room join: %d, want 404", resp.StatusCode)
	}
}

func TestCreateRateLimit(t *testing.T) {
	cfg := testConfig()
	cfg.CreatePerMinute = 2
	_, base := startTestServer(t, cfg)
	createRoom(t, base)
	createRoom(t, base)
	resp, err := http.Post(base+"/rooms", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third create: %d, want 429", resp.StatusCode)
	}
}
