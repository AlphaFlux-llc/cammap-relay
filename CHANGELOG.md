# CHANGELOG: cammap-relay

Real SemVer, newest first. An entry is added when something ships.

## 0.1.0, 2026-11-30

- First release. Ephemeral rooms (5 minute life) with a random room
  id, a 6 digit pairing code, and a per-room desktop secret.
- Phone joins by id plus code, or by code alone; posts single JPEG
  photos (1 MB cap, 24 per room) that are held in memory only.
- Desktop receives photos over one Server-Sent Events stream per
  room, held photos replayed first, byte for byte.
- Rooms die on expiry, on DELETE, or after 10 wrong-code joins.
  Nothing is written to disk; logs carry room open and close counts
  only, never codes, secrets, or photo data.
- Deployed on alphaflux.net under the /cammap-relay path prefix.
