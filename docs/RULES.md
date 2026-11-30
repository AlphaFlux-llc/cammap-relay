# RULES: cammap-relay

The law for this repo. Any builder who opens this repo reads this
file first. If a change breaks a rule here, the change does not land.

## The no-storage law (the reason this service exists)

- The relay stores NOTHING. Rooms and photos live in process memory
  only. No disk writes, no database, no cache files, no queue on disk.
- Logs never carry photo data, room codes, or room secrets. Log lines
  may carry: room open, room close with a reason, photo counts, and
  byte totals. Nothing else about a room's contents.
- When a room dies (expiry, DELETE, or lock), its photos are gone.
  There is no recovery path and none may be added.
- No secrets exist in this design and none may be introduced: no API
  keys, no accounts, no tokens in config or environment. Room ids,
  codes, and secrets are minted per room in memory and die with it.

## Build rules

- Go, standard library first. A new dependency needs a reason written
  in the pull request; the default answer is no.
- Modularity: one job per file, files stay small. The grid is:
  main (wiring), handlers (HTTP contract), room (state), ratelimit,
  diag (logging), version.
- Every module ships debugging and linting from birth: structured
  logs through the diag channel, every refusal emitting its reason,
  and the local gate green before any push: build clean, go vet
  clean, gofmt clean, the full test suite passing, and the race
  detector clean on the root package.
- Features land one at a time, each behind its own commit, each
  deployed on its own. Versioning is real SemVer
  (major.minor.patch) plus the git history as the build trail.
- The relational map in docs/MAP.md is refreshed in the same commit
  as any change that adds, removes, or rewires a node.

## Security shape

- A room id is at least 128 bits of random, URL safe. The desktop
  secret is a separate random token of the same strength, returned
  once at creation.
- The 6 digit code is unique among live rooms and only ever pairs a
  phone to a room id. Wrong-code joins are counted per room; at 10
  the room locks and dies.
- Caps are config, not scattered numbers: photo size, photos per
  room, room lifetime, and rate limits all live in the Config struct.
- The production route is a path prefix on alphaflux.net through
  Traefik. The static site and this service stay separate apps; a
  change here never touches the site's files.
