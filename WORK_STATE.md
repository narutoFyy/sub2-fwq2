# Production deployment and existing GPT-6.2 whitelist backfill

Status: complete
Current task: none
Execution mode: state-main
Plan topology: linear
Child agents: none

## User authorization and boundary

- User explicitly requested production deployment and GPT-6.2 support for old accounts on 2026-12-01.
- Deploy verified source `1420223d8c0d3669520a3c52d79f6f651cc26adc` to all four existing application nodes; shared database remains on `.128`.
- Use actual runtime configuration and binary identity; retain credentials, user funds, groups, mappings, proxies and other services.
- Add missing GPT-6.2 identity entries to existing non-empty GPT text whitelists only. Preserve existing GPT-6.2 mappings; empty/unrestricted, image-only and non-GPT-provider maps require no change. Do not reactivate errored/paused accounts.
- No DNS/routing changes, source push, unrelated infrastructure updates, paid generation probes, or global Redis flush.
- Back up database and each running artifact/config before changes; stage a new immutable artifact, deploy `.189` first, then `.159`, `.110`, and `.67` last.
- Verify health, version/checksum, migrations, account-map invariants, authentication/admin access and frontend assets. Actual model entitlement remains outside non-generation verification.

## Tasks

| ID | Status | Work | Acceptance |
| --- | --- | --- | --- |
| P1 | done | Inventory, migration preflight, Linux artifact and scoped backfill plan | exact runtime identity, checksum-compatible old SQL, safe account cohort |
| P2 | done | Verified full DB backup and per-node rollback backups | nonempty archive, pg_restore listing/checksums; preserved env/binary |
| P3 | done | Gray deployment, migrations and GPT-6.2 account backfill | new app healthy; 5 migrations; only intended missing model entries changed |
| P4 | done | Finish all nodes, public/admin checks, cleanup and records | all nodes same artifact; real routes healthy; one runtime rollback per host; project state current |

## Execution record

- P4 main_verify -> done: post-cleanup health/version checks passed on all four nodes with unchanged PIDs and stable restart counts (0/0/1/0); exactly one runtime rollback remains per host. Temporary test ports 55462/56462 are closed. Final document links, credential guard and whitespace review passed. Knowledge-base project metadata updated only date, runtime summary and deployment-version row; credential section unchanged, unrelated existing vault changes preserved. Source stays unpushed. Delivery truth: production default-model UI, persisted whitelist backfill, admin/public routes and migrations verified; real model entitlement/generation and fresh password login remain untested.
- P4 implementing -> main_verify: all four actual running executable hashes and versions match; authenticated accounts/dashboard APIs pass, env files unchanged at mode 600. Main public health/settings/pages/assets pass via curl, existing native-browser admin session works, and both GPT-6.2 defaults are visible/selected. Initial Python public HTTP checks returned 403; no proxy/security changes were made, subsequent curl/browser evidence passed.
- Final bounded log review: no new database/checksum/panic/permission failures; `.110` tail contains its pre-recovery migration connection error. `.110` NRestarts remains 1; other nodes 0. Database/Redis have not restarted (both started 2026-11-04), bind only to existing private IP, and have no configured Docker healthcheck; real app/database operations pass. `.110` tunnel handshake age was 24 seconds at final check.
- Retention cleanup passed all four nodes: retained and rehashed only `20261201-before-gpt62-1420223d8` runtime rollback; removed exact superseded `20261127-before-img-2b3804f02`. Removed obsolete runtime binary under `20261103T055707Z-06748c071` on `.189`/`.159`, preserving source archives/records. Full database backup remains restricted and intact. Temporary local PostgreSQL 55462 stopped normally.
- Persistent production report: `docs/production-gpt62-20261201.md`; earlier merge report remains a historical local-stage snapshot with a link to production evidence. Final record/diff review and project metadata update complete.

- `.110` old shutdown hit existing 90s systemd timeout; new app initially could not connect to PostgreSQL. Live inspection found both WireGuard runtime endpoints had drifted to inner tunnel addresses and last handshake was several days old. Restored database `wg1` peer endpoint to its existing config value `64.83.11.110:51821` (no key/config/firewall changes); ping and DB connectivity recovered, app health/version/routes passed. New app restarted once during recovery; subsequent health stable.
- Scoped account rollback SQL was executed as a rollback-only preview against all 84 updated rows: compare-before-write guard, restoration and outbox statements passed, final ROLLBACK confirmed; production account mappings remain patched.

- P3 implementing -> main_verify -> done: `.189` healthy at new version; all 5 migrations applied (318 total records), authenticated admin list/dashboard and 6 embedded assets return 200. Backfill committed exactly 84 accounts; protected-field hash and exact expected mapping checks passed in transaction, no eligible rows remain missing either key. Active explicit GPT-6.2 maps: 29 accounts. Scoped rollback SQL saved with compare-before-write guard next to full database backup.
- P4 pending -> ready -> implementing: `.159` activated and verified with unchanged env and zero restart loops; `.110` activated after restoring its pre-existing stale WireGuard peer endpoint; `.67` activation is last.

- P1 implementing -> main_verify -> done: migration compatibility and Linux artifact verified; 84-row production backfill preview rolled back, no provider-specific map changes. Scoped SQL tested with 12 local representative fixtures; repeated apply is idempotent.
- P2 pending -> ready -> implementing -> main_verify -> done: full online MVCC PostgreSQL backup 517,450,337 bytes, pg_restore archive list 1377 entries, SHA256 verified; each node running binary, env, unit and app config copied and hash-matched in restricted rollback directory. All four staged artifacts match SHA256 `1301316b86bd315d4a6e062e52684ac28dddbf0de664e124a0feb7e7acaa39fd`.
- P3 pending -> ready -> implementing: start `.189` gray release only after verified backups and successful scoped backfill preview.

- P1 pending -> ready -> implementing. Pressure check: empty maps already allow all, and some OpenAI API-key accounts only proxy images/Gemini/MiniMax. Updating all OpenAI rows would incorrectly advertise GPT-6.2 for those providers. Cohort requires an existing GPT text mapping; add only absent keys, retain every existing entry.
- Runtime inventory: four binaries are `0.2.19-img.2b3804f02`, SHA256 `11ac5613d7e3716ef97f27e71400b99aa71736d224b0271068d5bb6953937703`; systemd layout confirmed. `.110` uses port 8090, other nodes use 18080. Existing release manifest is stale and will be replaced after activation.
- Database has 313 migration records (one historical production-only entry); all 312 matching local SQL files match the runner's TrimSpace SHA256. Exactly 5 new official migrations pending; do not rewrite historical checksums.
- Initial backfill cohort: 84 non-deleted GPT text accounts (63 OAuth, 21 API key); exclude 7 provider-specific/image maps and leave unrestricted/already-complete maps untouched. Recheck transaction-time cohort before update.
- Linux amd64 CGO-free embedded build passed; immutable version `0.2.26-gpt62.1420223d8`; artifact manifest held in private temporary operations directory.

---

# Official upstream sync and default GPT-6.2 support

Status: complete
Current task: none
Execution mode: state-main
Plan topology: linear
Child agents: none

## Confirmed scope

- User selected full official main merge, preserving fork behavior, with default GPT-6.2 support after account import as the priority.
- Local repository and local test fixtures only. No push, production deployment, production account edits, or paid upstream probes.
- Reuse official Wei-Shaw/sub2api; local changes limited to merge compatibility and necessary regression coverage.
- Preserve manual model restrictions. Report old persisted whitelist limitations separately.
- Safety checkpoint: `26ab9e17d`, preserving all 21 pre-existing modified files (506 insertions / 155 deletions).
- Working branch: `sync/official-main-gpt62-20261201`.
- Delivery truth: local tests and representative import/forwarding harness only; actual account entitlement and production remain unverified.

## Tasks

| ID | Status | Work | Verification |
| --- | --- | --- | --- |
| T1 | done | Snapshot and lock official target | clean checkpoint, exact upstream SHA |
| T2 | done | Merge official main; retain fork behavior and migration compatibility | no conflict markers, migration review, compile |
| T3 | done | Verify GPT-6.2 import defaults, catalog, scheduling, forwarding, pricing | focused frontend/backend harness and regression tests |
| T4 | done | Full regression/build and final delivery review | backend unit/integration where available, frontend critical tests/build, diff review |

## Execution record

- T4 main_verify -> done: final `go test -tags=unit -json ./...` exited 0: 31,587 test/subtest passes, 46 skips, zero failures; 60 package passes and 51 no-test/skipped packages. Full service suite completed in 282.5s.
- Final embedded backend rebuild passed; binary reports 0.2.26. Frontend production build and lint passed. All scoped checks complete; no outstanding user decision.
- Temporary isolated PostgreSQL 55462 and Redis 56462 stopped normally. No task-owned application service left running. No production operations, push, account edits or paid upstream calls.
- Persistent acceptance and landing checklist: `docs/upstream-sync-20261201.md`. Existing production deployment facts remain unchanged, so knowledge-base project metadata requires no update.

- T4 implementing -> main_verify: repaired capacity-shed rules passed focused regressions; final whole-backend run subsequently passed (see completion record). Repository polish tests passed; embedded backend rebuilt after final cleanup.
- Final diff review: 312 historical migration SQL files remain byte-identical. No unresolved conflicts or source conflict markers. Official new migration 250 contains a pre-existing trailing blank line; preserve upstream bytes/checksum and allow only that whitespace class during final guard.

- Unified overload handler repair: official model-rule stream tests plus fork overload cooldown tests passed.
- Projection regression: real PostgreSQL auth lookup preserved extra-group ultrafast/privacy fields; JSON auth-cache roundtrip passed for primary and extra groups.
- Upgrade fixture passed: checkpoint SQL -> merged SQL applied exactly 5 new migrations, preserved old checksums and a 17.25 balance, retained fork schema, and repeated startup was idempotent.
- Frontend lint passed. Adjacent CC Switch/model-whitelist selector tests: 65 passed. Go Wire regenerated successfully using versioned tool invocation (plain go generate lacked the tool-only go.sum entry; application dependencies unchanged).

- T4 main_verify -> needs_fix -> implementing: full backend unit suite exposed 3 official capacity-shed model-rule groups failing because stream path called fork default cooldown directly. Stream handling now goes through the unified account error handler: explicit official model-scoped rules first, preserved fork default otherwise. Focused + full service regression required after repair.

- T2 implementing -> main_verify -> done: all 16 conflicted files integrated, core protocol/migration tests and compilation passed; no historical SQL bytes changed.
- T3 pending -> ready -> implementing -> main_verify -> done: actual Vue import component sends GPT-6.2 Sol/Astra identity whitelist; backend import fixture preserves it and scheduler support; official GPT62 forwarding/effort/pricing/catalog tests pass. Pressure check: showing a dropdown is insufficient; verify persisted imported credentials and outbound identity instead. Existing explicit restrictions remain unchanged.
- T4 pending -> ready -> implementing. Pressure check: mocks can miss SQL/schema behavior and fork funds; use disposable PostgreSQL 16 and Redis, complete repository integration suite, financial fixtures, and builds. No application or production database used.
- Frontend critical suite: 620 passed; additional import/default-model suite: 85 passed. Production frontend build passed.
- Repository integration: passed via Go overlay replacing only Docker dependency startup with isolated local PostgreSQL/Redis; original repository test bodies and merged migrations unchanged. Temporary overlay path recorded in `/tmp/sub2-upstream-verify-path`; log `/tmp/sub2-upstream-integration.log`.
- Referral/trial/batch-image safety: both PostgreSQL suites passed, including new combined billing expiry/milestone/idempotency case.

- Semantic integration: upstream ApplyBatch would bypass fork trial expiry/referral rewards. Balance-bearing batches now reuse per-command fork accounting within one deduplicated transaction; non-balance batches retain upstream aggregation.
- Migration review: runner keys by complete filename/checksum, so overlapping numeric prefixes do not collide. All previously committed migration SQL preserved byte-for-byte; new official filenames retained.

- T1 implementing -> main_verify -> done: checkpoint and isolated branch verified. Official target `ce3a27912e00687172ec83e10abd738154bd5593` (fetched at execution).
- T2 pending -> ready -> implementing. Pressure check: successful textual merge may bypass fork affiliate accounting or drop extra-group security projection. Review semantic conflicts and exercise both old/new paths. Prefer upstream implementations with narrow fork compatibility integration.

- 2026-12-01 T1 pending -> ready -> implementing. Pressure check: snapshot must include all pre-existing work; clean Git plus checkpoint tree is the evidence. Separate branch provides a smaller rollback boundary than editing main.

---

# Model Radar implementation

Status: complete
Current task: none
Execution mode: state-main
Plan topology: linear

## Rules

- Execute one radar task at a time and verify it before activating the next task.
- Preserve all pre-existing uncommitted work; radar writes stay within the new model-radar files plus integration points and this state file.
- Support only active OpenAI groups; never expose account IDs, names, credentials, or upstream response secrets to regular users.
- Run locally only; do not deploy, migrate production, commit, or push.
- Keep IQ efficiency and station recommendations as explicit unimplemented placeholders; do not fabricate metrics.

## State Machine

pending -> ready -> implementing -> main_verify -> done
main_verify -> needs_fix -> implementing
done -> ready(next task)

## Tasks

| ID | Status | Depends on | Scope |
| --- | --- | --- | --- |
| T-RADAR-001 | done | none | Backend schema, OpenAI group probe service, APIs, and scheduler integration |
| T-RADAR-002 | done | T-RADAR-001 | User radar page, navigation entry, and admin configuration/review UI |
| T-RADAR-003 | done | T-RADAR-002 | Focused tests, local build, browser verification, and diff review |

## Active Task

None. Local verification completed; no deployment, migration execution, commit, or push performed.

Reuse source: existing Sub2API OpenAI account test service and group/account repositories.

Custom-code boundary: radar persistence, aggregation, classification, route handlers, and scheduler glue only; upstream request/auth behavior remains supplied by AccountTestService.

## File Access Requests

None; state-main execution does not delegate file access.

## Transition Log

- 2026-09-16: user explicitly invoked `$work`; confirmed a linear state-main implementation for the OpenAI-only model radar.
- 2026-09-16: T-RADAR-001 ready -> implementing.
- 2026-09-16: T-RADAR-001 implementing -> done (schema, repository, OpenAI group probe, APIs, scheduler, cleanup).
- 2026-09-16: T-RADAR-002 pending -> done (user/admin pages, routes, navigation, API clients, i18n).
- 2026-09-16: T-RADAR-003 pending -> done (focused Go tests, full compile, frontend typecheck/build, local route smoke test, diff check).

---

# Local Sub2API account importer

Status: complete
Current task: none
Execution mode: state-main
Plan topology: linear

## Rules

- Execute one importer task at a time and verify it before activating the next task.
- Preserve all pre-existing uncommitted work; importer writes stay under `backend/cmd/sub2api-importer/` plus this state file.
- Reuse the native Sub2API Admin API for account creation, updates, identity matching, expiry logic, and group binding.
- Do not connect to a real Hub, deploy, migrate, commit, or push.
- Never log or persist Admin Keys, access tokens, or refresh tokens.
- Final verification: focused Go tests, integration tests against an `httptest` Hub, browser workflow checks, screenshots at 1440x900 and 390x844, and diff review.

## State Machine

pending -> ready -> implementing -> main_verify -> done
main_verify -> needs_fix -> implementing
done -> ready(next task)

## Tasks

| ID | Status | Depends on | Scope |
| --- | --- | --- | --- |
| T-IMPORT-001 | done | none | Loopback server, local request guard, Hub URL/client, groups/import transport |
| T-IMPORT-002 | done | T-IMPORT-001 | Bounded credential parsing, wrapper normalization, safe preview, import model and idempotency |
| T-IMPORT-003 | done | T-IMPORT-002 | Embedded Swiss-style operational UI and browser flow |
| T-IMPORT-004 | done | T-IMPORT-003 | Integration verification, README, local server handoff |

## Active Task

No active task. All importer tasks passed their configured verification gates. The built application is running at `http://127.0.0.1:8765` from `output/sub2api-importer/sub2api-importer.exe`.

Reuse source: current fork's `GET /api/v1/admin/groups/all?platform=openai` and `POST /api/v1/admin/accounts/import/codex-session` contracts.

Custom-code boundary: local loopback hosting, transport validation, request guarding, normalization, UI, and tests only. Existing Sub2API import services remain untouched.

## File Access Requests

None; state-main execution does not delegate file access.

## Transition Log

- 2026-09-04: user explicitly invoked `$work`; confirmed state-main, linear topology, and API wrap/integration reuse path.
- 2026-09-04: T-IMPORT-001 pending -> ready -> implementing.
- 2026-09-04: T-IMPORT-001 implementing -> main_verify -> done; focused Go tests passed against an `httptest` Hub, including redirect and redaction checks.
- 2026-09-04: T-IMPORT-002 pending -> ready -> implementing.
- 2026-09-04: T-IMPORT-002 implementing -> main_verify -> done; table tests, integration tests, `go vet`, and a 3-second fuzz run passed.
- 2026-09-04: T-IMPORT-003 pending -> ready -> implementing.
- 2026-09-04: T-IMPORT-003 implementing -> main_verify -> done; fake-Hub browser workflow, invalid JSON, upload, preview, import, idempotency replay, 1440x900/390x844 screenshots, zero-overflow check, and clean new-session console passed.
- 2026-09-04: T-IMPORT-004 pending -> ready -> implementing.
- 2026-09-04: T-IMPORT-004 implementing -> main_verify -> done; final Go tests (78.8% package coverage), `go vet`, JavaScript syntax, formatting, secret scans, binary health smoke test, final browser stale-group check, and live health check passed.
- 2026-09-04: importer plan complete; Windows binary SHA256 `76D257D18F1A5EFA32524877DCCBD489BBE2EE95BDCECC4733823DD465CA46A1` is running on loopback port 8765.

---

## Previous Completed Run

# OAuth account monitoring completion

Status: complete
Current task: none
Execution mode: state-main
Plan topology: linear

## Rules

- Execute one OAuth task at a time and review it before activating the next task.
- Preserve all existing uncommitted changes at `aca3478ba`; do not revert or rewrite unrelated work.
- Freeze all low-cost probing, OpenAI scheduling, probe migration, probe UI, and related dependency-injection changes.
- Do not run automated tests or add test files during this run.
- Do not connect to `23.148.228.159` or `23.148.228.189`, deploy, run production migrations, perform real upstream probes, commit, or push.
- Verification is limited to static code review and `git diff --check`.
- Keep the OAuth monitor's Redis/database leader lock and legacy APIs compatible.
- Never log OAuth credentials or PushPlus tokens; API responses must keep PushPlus tokens masked.

## State Machine

pending -> ready -> implementing -> main_verify -> done
main_verify -> needs_fix -> implementing
done -> ready(next task)

## Tasks

| ID | Status | Depends on | Scope |
| --- | --- | --- | --- |
| T-OAUTH-001 | done | none | Backend timeout, bounded concurrency, error propagation, notification success semantics, manual-cycle API |
| T-OAUTH-002 | done | T-OAUTH-001 | Always-visible entry, resilient right drawer, refresh/manual check, sequential authoritative saves |
| T-OAUTH-003 | done | T-OAUTH-002 | OAuth-only scope, compatibility, secret-handling and static diff review |

## Active Task

No active task. All OAuth-only tasks passed their configured static verification gates.

## File Access Requests

None; state-main execution does not delegate file access.

## Transition Log

- 2026-09-02: user narrowed the confirmed plan to OAuth monitoring only and explicitly invoked `$work`.
- 2026-09-02: execution mode confirmed as state-main, topology linear; T-OAUTH-001 -> implementing.
- 2026-09-02: low-cost probing, OpenAI scheduling, automated tests, servers, deployment, commit and push frozen by user instruction.
- 2026-09-02: T-OAUTH-001 -> main_verify -> done; static diff and route/secret review passed, `git diff --check` clean. Local Go formatter was unavailable and automated checks remain intentionally skipped.
- 2026-09-02: T-OAUTH-002 -> implementing.
- 2026-09-02: T-OAUTH-002 -> main_verify -> done; drawer flow, persistent entry, mixed selection, sequential save/reload and API export reviewed; `git diff --check` clean.
- 2026-09-02: T-OAUTH-003 -> implementing.
- 2026-09-02: T-OAUTH-003 -> main_verify -> done; duplicate settings controls, legacy endpoints, token masking/logging and frozen-scope boundaries reviewed; whole-worktree `git diff --check` clean.
- 2026-09-02: OAuth-only plan complete. Automated tests, browser checks, servers, deployment, commit and push remain intentionally untouched.
