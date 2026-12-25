# Demand replays unchanged answers from a launcher-side cache

Status: proposed

## Context

`spindrift demand` answers how many issues each dispatch kind would take, and a
caller polls it. Every poll reads every list, issue and dependency answer in
full, though most are unchanged between polls and a tracker or forge that
sends an `ETag` or `Last-Modified` will say so with a `304`. Issue #8602,
under parent #8594, asks `demand` to send those validators back.

A Connector cannot do this itself. It has no filesystem to keep an answer in
and no channel to carry a flag or a cache location in, and the Connector
protocol is a published surface this change should not touch. The launcher
sends every Connector HTTP request in `connectorhost.Network.do()`, after the
row's `Authorize` has attached a credential, so one place sees every read.

## Decision

1. **The cache sits in `Network.do()`, in the launcher.** A GET with no
   validator of its own is made conditional from a stored entry; on a `304`
   the Connector receives the stored `200`; a `200` carrying a validator is
   stored and one carrying none stores nothing. A tracker without validators
   is read in full, so the flag is safe for every tracker. The Connector
   protocol is unchanged.

2. **A request that already carries `If-None-Match` or `If-Modified-Since`
   passes through untouched.** The GitHub Connector's in-memory ready count
   in the Daemon keeps its own `304`s; the launcher never rewrites a
   validator a caller chose.

3. **An entry's key is a SHA-256 digest over the Connector's name, the
   credential's identity, the method, the URL, the other request headers
   and the request body.** The credential's identity is the SHA-256 of the
   `Authorization` value the row attached (Bearer or Basic). The credential
   is never stored, and a different credential misses, so one token never
   replays an answer read under another's permission.

4. **One versioned file in the working directory, in the manner of the
   registry probe cache.** `.spindrift/demand-answer-cache.json` holds
   `{"version":1,"entries":{...}}`, mode 0600, written whole and renamed into
   place. A missing, unreadable, corrupt or wrong-version file loads as empty:
   the cost is one full read, never a failed probe. A failed save is one
   stderr line and changes neither the record nor the exit code.

5. **Opt-in, and `demand` only.** `--answer-cache` is argv-only; the Daemon
   never passes it, and no other verb accepts it, so any run that claims an
   issue reads fresh. The Demand record and its `v` are unchanged. The audit
   log records the wire status, so a replay reads as a `304`.

6. **The file is bounded, kept by use, and shared without a lock (#8603).** A
   save writes only the entries the run looked up or stored, taken most
   recently used first and skipping any that would push the file past 8 MiB,
   so a large recent entry can be dropped while a smaller older one is kept.
   So an issue that left the queue drops out on the next save, and a probe
   that fails saves nothing, since it saw only part of the queue. Two runs in
   one working directory do not lock: a save never re-reads, writes a
   temporary file and renames it, so the last writer wins and the file is
   always whole. The loser's new answers cost the next run a full read, never
   a wrong answer. Entries decode one by one and an unknown field loads and
   is erased when that build next saves the entry, so builds within one
   breaking series share the file and a newer build later reads that entry
   with the field at its zero value: it costs that field, never a failure; an
   entry a build cannot decode is a miss, and a different file version loads
   empty and is overwritten by the next save.
   The version stays 1 while fields are added as optional.

## Considered Options

- **A cache in the Connector.** Rejected: a Connector has no filesystem and
  no config channel, so a cache there needs a protocol change to carry both.
- **Wrap `Client.Transport` with a caching round tripper.** Rejected: `send()`
  copies the client, and the address checks read its transport, so a wrapper
  is either lost on the copy or breaks the checks.
- **Cache by default.** Rejected: the flag changes what a read sees, and a
  caller that wants every answer fresh should not have to ask for it.
- **Key on the credential itself, or leave it out of the key.** Rejected: the
  first writes a secret to disk; the second lets one credential replay an
  answer another's permission read.
- **Lock the file and merge on save (`flock`).** Rejected: a lost save only
  costs the next run a full read, and a lock adds a failure mode to a probe
  that must never fail on its cache.
- **Bump the file version for each new field.** Rejected: a bump makes every
  older build discard the file. Fields are added as optional within a
  breaking series, and a build ignores what it does not know.

## Consequences

- A poll of an unchanged tracker moves `304`s instead of bodies, with no
  Connector change and no new field in the record.
- The cache file is a new local artifact under `.spindrift/`; deleting it
  resets the cache.
- The file is bounded by 8 MiB and by what the last successful run used.
  Concurrent runs sharing a working directory can lose each other's entries
  (a lost entry is one full read, never a wrong answer).
