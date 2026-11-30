# MAP: cammap-relay

The whole system at a glance. Every node, every wire, marked LIVE,
PLANNED, or ABSENT, with its source. When a node or wire changes,
this file changes in the same commit.

## The grid

| Node | Kind | Status | Source | Owns |
| --- | --- | --- | --- | --- |
| cammap-relay service | service | LIVE | this repo (main.go, handlers.go, room.go, ratelimit.go, diag.go, version.go) | Ephemeral rooms, photo pass-through, the events stream |
| Room store | module | LIVE | room.go | Live rooms in memory: ids, codes, secrets, held photos, expiry |
| HTTP contract | module | LIVE | handlers.go | The routes in README.md, every refusal with its reason |
| Rate limiter | module | LIVE | ratelimit.go | Per-IP room creation and code-join caps |
| Diag channel | module | LIVE | diag.go | Structured logs: room open and close, counts and bytes only |
| Desktop CamMap tab | external | LIVE (page wiring is a later pass) | alphaflux-web repo, cammap.html | Creates rooms, shows the QR, receives the events stream |
| Phone browser | external | LIVE (page wiring is a later pass) | alphaflux.net/cammap link page, later pass | Joins with the code, posts JPEG photos |
| Traefik route /cammap-relay | service | LIVE | Dokploy Traefik dynamic file cammap-relay.yml | Path prefix routing on alphaflux.net, prefix stripped before the service |
| Disk storage | storage | ABSENT, by law | none | There is none. See docs/RULES.md |

## Links

| From | To | Kind | Backlink |
| --- | --- | --- | --- |
| Desktop CamMap tab | cammap-relay service | calls (POST /rooms, GET events, DELETE) | Service pushes photo events back on the same stream |
| Phone browser | cammap-relay service | calls (POST join, POST photos) | Service answers with plain status codes only |
| cammap-relay service | Room store | reads and writes (in memory) | Store emits room open and close through diag |
| Traefik route /cammap-relay | cammap-relay service | routes (path prefix, stripped) | none |
| cammap-relay service | Disk storage | none, by law | none |

## Flows

1. Pairing: the desktop creates a room, gets the id, code, and
   secret, and shows the code as a QR. The phone joins with the code.
2. Photos: the phone posts one JPEG per call. The relay holds it in
   the room and pushes it to the desktop's stream at once; if no
   desktop is connected, the photo waits in memory for the replay.
3. Death: at expiry, on the desktop's DELETE, or after 10 wrong
   codes, the room and every photo in it are gone. Nothing remains
   to clean up because nothing was ever stored.
