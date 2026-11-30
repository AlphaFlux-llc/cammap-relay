# cammap-relay

The phone link relay for CamMap (alphaflux.net/cammap). A desktop
CamMap tab opens a room and shows a QR code; a phone joins the room
with a short code and sends photos; the relay passes each photo
straight to the desktop tab over a Server-Sent Events stream.

**The relay stores nothing.** Rooms and photos live in process memory
only. Nothing is written to disk, nothing is logged except room open
and close lines with photo counts and byte totals. When a room dies,
its photos are gone. That is the security promise this service was
approved on, and docs/RULES.md carries it as law.

## Running

```sh
go build -o cammap-relay .
PORT=8080 ./cammap-relay
```

Or with Docker:

```sh
docker build -t cammap-relay .
docker run -p 8080:8080 cammap-relay
```

## Contract

Base URL in production: `https://alphaflux.net/cammap-relay`
(the prefix is stripped by Traefik; the service itself serves clean
paths).

| Call | Who | Shape |
| --- | --- | --- |
| `POST /rooms` | desktop | Creates a room. Returns `room_id`, `code` (6 digits), `secret` (returned once), `expires_at` (5 minutes out). Rate capped per source IP: 10 per minute. |
| `POST /rooms/{id}/join` | phone | Header `X-Room-Code` (or JSON body `{"code": "..."}`). 200 with room facts. Wrong code: 403, counted; 10 wrong codes lock and kill the room. |
| `POST /join-code` | phone | Fallback when the phone knows only the code. Body `{"code": "..."}` returns `room_id`. Rate capped per source IP. |
| `GET /rooms/{id}` | either | Tiny status. Header `X-Room-Code` or `X-Room-Secret`. |
| `POST /rooms/{id}/photos` | phone | Header `X-Room-Code`, `Content-Type: image/jpeg`, body is one JPEG, at most 1 MB, at most 24 photos per room. 201 with `index`, `size`, `photos`. |
| `GET /rooms/{id}/events` | desktop | Header `X-Room-Secret`. Server-Sent Events: `ready`, then one `photo` event per photo (`index`, `size`, `data` as a `data:image/jpeg;base64,...` string), held photos replayed first. One stream per room; a second live connect gets 409. Wrong secret: 403. |
| `DELETE /rooms/{id}` | desktop | Header `X-Room-Secret`. Closes the room now. 204. |
| `GET /health` | anyone | `service`, `version`, live `rooms` count. Nothing else. |

Rooms die at expiry (swept at least every 30 seconds), on DELETE, or
when locked by wrong-code attempts. After death, the id and code
return 404 everywhere.

## Development

```sh
go test ./...   # also clean under -race
go vet ./...
gofmt -l .
```

Version: see CHANGELOG.md. This service is at 0.1.0.
