# Spec

2026-12-07; see [intent](intent.md) and [validation](validation.md). Code: `go/live_create_claim.go`, `createLiveRegistration` in `go/live_create.go`.

## Claims

`adbc:{meta}:live:1:creating` is a HASH in the metadata slot. It maps a prefix to `"<expiry ms> <token>"`, where the token is the creation's generated index name. Two prefixes overlap when they are equal or one is a prefix of the other (`prefixesOverlap`).

**Reserve** (`liveCreateReserveLua`, one FCALL). It replaces `reserveLive` for creation only.
1. Like before: refuse while the named schema's DROP SCHEMA tombstone exists (-2), refuse an existing name or a full registry (0/-1).
2. Read the server's `TIME` and walk the claims.
   - An unexpired overlapping claim refuses the reservation (-3).
   - An expired claim is removed if it overlaps, or if the claims HASH is full (1024 entries).
   - Still full afterwards refuses the reservation (-4).
3. Write the claim, expiring 10 minutes from now, and the building record.

Refusals write nothing. They map to SQLSTATE `55006` (object_in_use, ADBC `InvalidState`); 0/-1/-2 keep their old errors. An uncertain reply is reported as before ("inspect before retrying") and never resent.

**Recheck** (`requireNoOtherLiveIndex`). After reserving and before `FT.CREATE`, creation lists the indexes and reads `FT.INFO` of every other live index (`adbc_live1_{meta}_…`). If one of them has an overlapping prefix, creation fails with the same `InvalidState` "already covers prefix" error a later creator gets. It first withdraws its building record and its claim (`liveCreateWithdrawLua`; each is removed only if it is still this creation's). An unreadable live index also fails creation and withdraws. Application indexes are not part of this check: SQL creation still refuses them beforehand (`requireUnusedLivePrefix`), and Arrow creation still allows them.

**Publish** (`liveCreatePublishLua`, one FCALL). It replaces `publishLive` for creation only. It requires the building record to be unchanged and the claim to carry this creation's token, whether or not it has expired. Then it writes the ready record and deletes the claim. Without the claim it returns -1, which maps to `40001`. The building registration and its index remain, and `DROP TABLE` or `live unregister` removes them.

`ResumeLiveHashes` still publishes a building registration through `publishLive`, without a claim.

## Why at most one of two overlapping creations publishes

Let A and B overlap and both publish. Each one's publication found its own claim, and the claims HASH holds one claim per prefix. When B claimed, one of the following held, and each leads to a contradiction:
- **A had not claimed yet.** A's later claim was then refused (B's claim was unexpired), unless B had published (removing it) or B's claim had expired and A removed it.
  - If B had published, B's index already existed, so A's recheck after reserving saw it and A withdrew.
  - If A removed B's expired claim, B's publication found no claim with its token.
- **A had published.** Then B's recheck after reserving saw A's index.
- **A's claim had expired and B removed it.** Then A's publication found no claim with its token.

Everything relies on the claims, registry and tombstone being in one slot and changed only by FCALL. The recheck also relies on `FT._LIST`/`FT.INFO` showing an index once its creator has seen it ready, which publication requires.

## Checks

`go/live_create_claim_integration_test.go`, on the snapshot fixture (CI's snapshot shards select it through `newSnapshotHarness`):
- `TestLiveCreateRechecksAfterReservation`: A pauses after its checks, before reserving. B creates on `race:`. A resumes and gets the `InvalidState` refusal, with no registration or claim left, and only B's index covers `race:`. On `main` A succeeds.
- `TestLiveCreateClaimRefusesOverlap`: while A holds its claim, B gets `55006` on `race:`, `race:sub:` and `rac`, and succeeds on `racer:`. A then succeeds, and no claims remain.
- `TestLiveCreateClaimLostBeforePublication`: A's claim is replaced before it publishes. A gets `40001`, its registration stays building, the other claim is untouched, and `DROP TABLE` removes the registration and its index.
- `TestLiveCreateClaimExpiry`: an expired overlapping claim is replaced and an unrelated expired one is kept. An unexpired claim refuses `busy:`, `busy:x:` and `bu` but not `bus:`.
- `TestLiveCreateConcurrentPrefix`: eight connections race on `race:`, then four on `ov:` against four on `ov:a:`. Each round has exactly one success; the rest get `55006` or "already covers", and no claims or extra registrations remain.
- `TestLiveArrowCreateRefusesLivePrefix`: Arrow creation on a prefix that a SQL live table covers is refused, with no row, registration or claim left.

## Risks

- Arrow creation now refuses a prefix that another live table's index covers or sits inside. Before, two live tables over one prefix could be created that way, one after the other.
- Creation reads `FT.INFO` of every live index once more. That costs one call per live table; there are at most 1024 per registry.
- A creation that takes longer than 10 minutes from reservation to publication can lose its claim to an overlapping creator and then fails with `40001`. Between reservation and publication there is only an empty-prefix index creation and its readiness wait.
