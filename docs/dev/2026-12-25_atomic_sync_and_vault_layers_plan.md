# Atomic sync before vault layers

**Status (2026-12-25): whole-sync atomicity, the order of work and four V2 decisions are approved.** The client sends the intended changes with the final commit. After a server restart, only uncommitted runs start over. Each vault allows one active sync without blocking independent writes. Atomic sync replaces legacy sync without a compatibility period. These decisions are not implemented. Only V1 contract tests are authorized for now. The rest of the protocol and later designs await approval.

Start with V1 tests. Use the results to decide the protocol and compatibility policy with the owner in V2. Only then implement immutable versions, client changes and release isolation (V3–V5). Vault layers (L1–L3) come after the V5 acceptance checks. Assign a fresh implementer to each step. The owner and the coordinating reviewer review every PR against that step's acceptance criteria.

Source baseline: trip2g `c9da00ec`, pinned `obsidian-sync` `dc0bae15`. Paths starting with `src/` refer to the sync repository. The experiments below ran on disposable fixtures. Neither whole-sync atomicity nor vault layers are implemented in the product.

## Target behavior, not current guarantees

One successful sync publishes all its changes to the server's `latest` tree together. This includes new and changed notes, layouts, attachment changes, hides and restores. A changed visible file gets one immutable version containing its text and exact set of attachment references. A hide changes membership, not old content. No-op sync creates no version. No partial sync may reach a release. This is a server guarantee, not a distributed transaction with a user's local filesystem.

A successful sync does not move `live`. A release selects the committed original tree. Its visible contents must not change when a later sync replaces an attachment, changes a layout or hides a path. Derived layers come later. Test the actual live snapshot with draft display disabled; showing drafts is a separate presentation setting.

## Cancel, recover or undo?

| Situation | Required behavior |
|---|---|
| Client quits or upload fails before commit | Keep the prior tree. Discard abandoned work automatically, including unreferenced objects. A client cannot be required to send a final request. |
| Explicit cancel before commit | Optional convenience for early cleanup. If added, scope it to the authorized run, make retries safe, and test it racing commit. Cancellation must never reverse an accepted commit. |
| Commit fails | Roll back the database transaction. Do not mark the local sync successful. No partial cache, events or visible links. |
| Commit reply is lost | The outcome is unknown, not a failure. Reconcile with authoritative state or retry the same operation idempotently. Never undo someone else's later commit. Test both outcomes and a competing edit before recovery. |
| A bad release is live | Use `admin.makeReleaseLive(input: {id: …})`, not a new undo API. After release isolation is fixed, switching restores that release's complete tree without moving `latest`. |
| A bad sync already succeeded | Switching `live` does not undo `latest`. Correct the source and sync a new revision. Restoring an arbitrary historical sync as a new change is a separate feature, not a requirement for atomicity. |

Recommendation, not a settled API: no required rollback mutation. Automatic cleanup is required either way. An explicit abort saves temporary space after a large cancelled upload; it costs another authenticated operation and cannot cover crashes.

## Track 1 — immutable versions and publication

Each step has a testable exit. Changes in separate repositories must name compatible revisions. Do not ship an intermediate combination that silently applies a partial sync.

### V1. Freeze the contract before touching the write path

Start with the client and server test suites, then run a built CLI through the actual GraphQL and multipart routes on a disposable site. Preserve tests for working behavior and record failures against the target contract. Do not make a passing test require a known bug. Leave production fixes and protocol changes out of V1. Capture CLI exit status, next-run decisions, committed version IDs, hashes, served bytes and release membership, not just HTTP success. Include legacy databases and `skipCommit` false callers.

Baseline checks: `src/sync/execute.ts` can commit after partial success. `src/sync/upload-retry.ts` can return false; `src/sync/cli/env.ts` can swallow a commit error. `internal/case/pushnotes/resolve.go` reloads before final commit; `internal/case/commitnotes/resolve.go` processes a shared list. `internal/case/hidenotes/resolve.go` applies hides immediately. `internal/graph/schema.graphqls` marks uploads `@skipTx`. Preserve working retries, delayed attachments and unchanged Markdown hashes.

For the whole-sync contract, test the opposite of the partial-success expectation in `src/sync/execute.test.ts` ("updates syncState only for successfully pushed files"). Submit two changes with one in-band `hashMismatches` entry. The refused path can still appear in the full `pushNotes` response. Neither change may commit or advance the client's base. Repeat for hides. Check operation results, not just HTTP status or presence in the returned tree.

**Exit:** reproduce a rejected second file, ten failed retries, rejected commit, lost acknowledgement, hide-only run, overlapping clients with one credential and the old release reading a newer draft. List every writer, including `internal/gitapi/apply.go`, imports, `updateNotes`, watch and two-way sync. Record which operations are independent writes and which belong to a sync.

#### V1 writer inventory at the pinned revisions

These are source traces, not end-to-end results. A sync groups calls in the client; the server does not isolate those calls as a run. Case names below refer to `internal/case/<name>/resolve.go`.

| Entry point | Current write boundary |
|---|---|
| CLI `src/sync/cli/cmd.ts`, `watch.ts` | One-shot sync passes the two-way option to `executePlan`. Watch runs it in two-way mode at startup and on local changes. |
| Plugin `src/main.ts`, `src/env.ts` | Manual sync, first-sync migration and auto-push use `executePlan`. Live pull applies remote changes locally. |
| Browser `src/sync/browser/index.ts` | `BrowserEnv.sync` filters by the two-way option but calls `executePlan` with its one-way default. The admin UI (`assets/ui/admin/sync/sync.view.ts`) uses one-way sync via the checked-in `assets/ui/sync/browser-sync.js` bundle. |
| Shared `src/sync/execute.ts` | Batches pushes, hides local deletions and reconciles attachments, including uploads for unchanged text. Only counted pushes or uploads trigger `commitNotes`; hides and two-way conflict pushes (`keep_local`, `keep_both`) alone do not. |
| `pushnotes`, `insertnote`, `commitnotes` | Sync and standalone pushes share `InsertNote`: restore hidden paths and insert a version for new or changed text. Changed pushes reload `latest`. `skipCommit: true` defers post-save work, not the writes. `commitNotes` reads and clears all `note_uncommitted_paths` (`queries.read.sql`, `queries.write.sql`). Empty pushes only read the tree. |
| `hidenotes` | Standalone or during sync, `HideNotePath` applies immediately. Reload, remove webhooks and SSE do not wait for `commitNotes`. |
| `uploadnoteasset` | Standalone or during sync, `skipCommit` defers reload, not linking. New assets and links share a separate transaction before object upload (`cmd/server/tx_methods.go`, `internal/db/tx_queries.go`); reuse calls `UpsertNoteVersionAsset` directly. |
| Editor `assets/ui/editor/pane/pane.view.ts` | Independent saves use `pushNotes` without `skipCommit`. Creation uses `updateNotes`. |
| `updatenotes` | Independent upserts, patches, metadata edits and hides call `InsertNote` or `HideNotePath` without `commitNotes`. Other callers include `assets/ui/user/tasklist/save.graphql` and `cmd/fleet/internal/fleet/remotekb.go`. |
| `backjob/deliverchangewebhook`, `backjob/delivercronwebhook` | Independent response writes call `InsertNote` directly, then handle reload and post-save work themselves. |
| `backjob/importtelegramchannel` | Independent import pushes the index and note batches without `skipCommit`, then uploads media with `SkipPrepare`, without a final `commitNotes`. |
| Git `internal/gitapi/apply.go` | A separate push/upload/commit sequence uses the same server cases. Deleted notes go through `cmd/server/notes.go:HideNotePaths` separately, after any commit, directly to `WriteQueries.HideNotePath`. |
| `admin/createrelease`, `admin/makereleaselive` | Independent of sync. Creation records latest note-view version IDs and selects the release; switching selects an existing release. Both reload `live`. |

**Mismatch coverage:** the plugin and CLI (`src/env.ts`, `src/sync/cli/env.ts`, `src/operations.graphql`) and browser (`src/sync/browser/index.ts`) send no `expectedHash` and do not select `hashMismatches` on push or hide. A stale-hash request therefore exercises the API, not a stock sync. `TestResolve_ExpectedHash` in both `internal/case/{pushnotes,hidenotes}/resolve_test.go` expects other paths to succeed. The client test above advances one file within a partial batch; `src/sync/sync-failures.test.ts` also advances a successful batch when another fails. Those expectations differ from whole-sync atomicity.

#### Run the V1 tests

Run each command separately. The default suites should pass. Both Go overlays and the client contract suite are expected to fail against the V1 baseline: they assert the target behavior.

From the server test PR root, with Node.js installed and the pinned `obsidian-sync` submodule initialized:

```sh
go test -tags dev ./...
go test -tags dev -count=1 -overlay=cmd/server/testdata/atomic-sync.json ./cmd/server -run '^TestAtomicSync'
TRIP2G_SYNC_CLI="$PWD/obsidian-sync/dist/trip2g-sync.mjs" go test -tags dev -count=1 -overlay=cmd/server/testdata/sync-cli.json ./cmd/server -run '^TestAtomicSyncCLI'
```

From the client test PR root (not the pinned submodule), with dependencies installed:

```sh
npm test
npm test -- --config vitest.contract.config.ts
```

### V2. Agree on the protocol and compatibility boundary

**Approved: send the intended changes with the final commit, not in a separate upfront declaration.** The client builds the list from what it selects, independently of which requests succeed. It covers note and layout text changes, restores, hides and selected attachments, including changes to attachments alone. Each selected attachment identifies the owning note or layout, the reference in that file and the expected content hash. The server checks the whole run against the list before publishing anything. A mismatch rejects the entire run.

The client discovers references as it goes (`src/sync/execute.ts`), including for unchanged text. A missing local ZIP can legitimately leave a declaration inactive. Once the client selects a ZIP for upload, a failed upload must stop the run, not turn into allowed absence. In the V1 test `TestAtomicSyncCLIRejectedSecondUploadPreservesBase` (`cmd/server/testdata/sync_cli_test.go`), HTTP 413 stops the second upload before it reaches the application. Today's `commitNotes` receives no list (`internal/case/commitnotes/resolve.go`), so the server cannot distinguish those cases. The new check can verify only the intent the client declares, not the contents of the local vault.

**Acceptance test to add:** change a note, hide another and select two attachments. Accept the first upload, reject the second with 413, then simulate a faulty client that submits the final commit anyway, listing both attachments. The server must reject the commit and leave `latest` unchanged: the old text remains, the other note stays visible and the first upload adds no link. An older attachment at the same reference with a different hash must not satisfy the check.

**Approved: after a server restart, start a new sync instead of resuming an uncommitted run.** The server must reject requests for the abandoned run without reopening it. The new sync may need to retransmit files. The server must automatically reclaim abandoned work and its share of the upload quota without deleting objects still in use.

A lost commit reply does not mean the run was uncommitted. If the server accepted the commit before restarting, recovery must still establish that outcome. Never replay the local changes blindly: another writer may already have changed the same files.

**Acceptance test to add:** restart the server after the first of two uploads, before commit. Verify that `latest` is unchanged and that both the second upload and a commit for the old run are rejected. Start a fresh sync and verify it can publish the complete change. Then restart after accepting a commit but before delivering its reply. Recovery must recognize the accepted commit without publishing it again or overwriting a later edit.

**Approved: allow one active sync per vault without blocking independent writes.** A competing sync gets a busy response even if it uses the same key or touches different paths. It cannot change or finish the active run. Editors and other independent writers can still save changes.

At commit, compare each path the sync touches with its original base, including hides, restores and attachment-only changes. A text hash alone cannot detect an attachment replacement. If any touched path has changed independently, reject the entire sync and preserve the independent edit. Changes to unrelated paths must neither prevent the sync from committing nor disappear when it does.

**Acceptance tests to add:**

- Pause the first sync during an upload. Start a second sync against the same vault with the same key and a different path. Expect busy, no publication and no change to the first run. Resume the first sync and verify that only its changes appear. After it commits, retry the second sync and verify that it publishes its own change without losing the first sync's changes. In a future test update, replace the concurrent-success expectation in V1's `TestAtomicSyncCLISharedKeyCannotPublishAnotherVault` (`cmd/server/testdata/sync_cli_test.go`): its two local folders target one server vault.
- While a sync edits one note and hides another, save an independent edit to the note being hidden. Verify the save succeeds and the sync commits neither change.
- Repeat with the independent edit on a third, untouched note instead. Verify the sync succeeds: `latest` contains both edits and the second note is hidden.
- Stage an attachment replacement and a hide. Independently replace the same attachment without changing the note text. Verify the sync fails, the independent bytes remain and the hide does not take effect.

**Approved: replace legacy sync in one coordinated upgrade.** No parallel sync protocol or fallback. Preserve independent writes. Test mixed, hide-only and attachment-only syncs: rejecting only `commitNotes` is too late, and a legacy hide can skip it entirely (`src/sync/execute.ts`). Verify that standalone saves still work where operations overlap.

| Client / server | Legacy server | Atomic server |
|---|---|---|
| Legacy client | Existing behavior, no atomicity guarantee. | Reject before any sync write. Tell the user to update the client. |
| Atomic client | Stop before writing and request a server upgrade. | Use whole-run atomic sync. |

**Obsidian:** tell users to update `trip2g sync` before any incompatible sync write. A Node test ran the committed `onboarding-vault/.obsidian/plugins/trip2g/main.js` with a stubbed Obsidian host and `Notice`, not the actual UI. A loopback server returned HTTP 200 with a GraphQL upgrade error on `FetchServerHashes`. In separate runs, `syncDirectory` and `runAutoPush` both sent `X-Plugin-Version: 1.0.8` and made no further requests. The manual notice included the upgrade message followed by JSON details. Auto-push said it couldn't reach the server. Verify both paths in Obsidian; the server response alone cannot make this installed plugin show the upgrade instruction on auto-push.

`X-Plugin-Version` is not a protocol check: the plugin sends it, but the CLI and browser do not (`src/main.ts`, `src/sync/cli/client.ts`, `src/sync/browser/index.ts`). Coordinate the Obsidian plugin, CLI and browser bundle with the server. Run the CLI served at `/_system/sync-cli.mjs` from the onboarding archive (`internal/case/system/synccli`). Update and test the CLI `0.3.5` pins in `.github/workflows/sync-docs.yml`, the first-push instructions in `scripts/simple-install.sh`, and the examples in `docs/en/user/cli.md`, `docs/ru/user/cli.md` and `docs/en/user/advanced.md`.

**Bundled CLI loopback checks, not a choice of protocol:** for an attachment-only replacement, an upload `ErrorPayload` printed the upgrade instruction but the CLI made ten attempts and exited 0. A GraphQL error on `FetchServerHashes` printed the instruction, stopped further requests and exited 1. In a mixed edit and hide, the CLI still sent `hideNotes` with `paths` after `pushNotes` was rejected.

**CLI `0.3.5` differs:** `src/sync/cli/env.ts` at that tag returns `[]` on hash discovery errors and omits `skipCommit` on uploads. Neither rejecting discovery alone nor checking `skipCommit` alone stops all legacy sync writes.

**Open hide policy:** a legacy hide-only sync can send the same unversioned `hideNotes(input: {paths: …})` as standalone callers in `scripts/record-harness/seed.mjs` and `scripts/sync-perf-load.mjs`. `hideNotes` also accepts `notes` entries with a `path` and optional `expectedHash` (`internal/graph/schema.graphqls`). The `hide` change in `updateNotes` is not equivalent: it skips the remove webhooks that `hideNotes` triggers (`internal/case/updatenotes/resolve.go`, `internal/case/hidenotes/resolve.go`). How to reject legacy sync while preserving independent hides remains undecided.

Distinguish runs by the same caller and bind each run to the vault and authenticated authority; a run ID is not a credential. Preserve scoped-write restrictions. Define completion and unknown-run errors. Hides must participate even when no note is pushed.

**Open owner decisions before coding:** how to distinguish sync from independent writes, acquire and identify a run, define accepted operations and expiry, store and reclaim unfinished work, retry requests and recover commit outcomes. The API remains open. Show exact migration SQL for approval before creating any migration file.

Agree on accounting for unfinished uploads against configured limits. `cmd/server/assets.go` currently checks the sum of recorded asset sizes (`queries.read.sql`, `SumNoteAssetsSizes`); objects staged outside that set would not count.

**Exit:** agree on observable outcomes for old/new client × old/new server, concurrent writes, cancellation versus commit, and ambiguous replies. The transaction must not span HTTP requests or remote object transfers.

### V3. Assemble and commit complete versions

Keep pending text, references and hides out of served views. Return enough private preview metadata to resolve uploads without exposing draft IDs as persisted version IDs. Verify bytes before linking. Prevent two writers of identical bytes from deleting each other's successful object. Recheck base versions and authorization at commit, including asset-only changes whose text hash did not change. Publish all changed paths in one short database transaction. Remove obsolete links from the new version only. The transaction, snapshot swap, restart recovery and post-save work must agree on which generation committed.

Fix reads with writes. `AllLatestNoteAssets` and `NoteAssetsByVersionID` in `queries.read.sql` inherit older links. Before V3 passes, resolve inherited-link compatibility for existing data and prove exact latest and historical reads for new versions. Remove a reference, then reintroduce the path without uploading the file. After restart the new version must have no attachment and the old version must retain its bytes.

**Exit:** interrupt page two of 101 notes, fail a local or S3 write, mismatch a hash, kill the server between uploads and around commit, replay requests and compete with an independent edit. Race two uploads that together exceed the configured budget; reject excess work, reclaim capacity after abandonment and restart, and keep referenced objects. Reopen storage from a new process. Prove no mixed tree, no lost acknowledged data, no stale overwrite, no leaked draft files and no premature notifications. Check history, actor attribution, indexes, caches, webhooks and SSE after retry. Exercise object cleanup while an older release still references the bytes.

### V4. Make clients finish only successful runs

Update shared sync logic and each transport. Fail visibly on any required operation error, including a false upload result. Persist the client's successful base only after confirmation; test both on-disk and in-memory state after failure. Confirm hide-only, multi-page, asset-only, interrupted, repeated and idle runs. Keep single-write paths and Git/import callers compatible under the agreed policy.

Recover uncertain runs before ordinary reconciliation. `src/sync/types.ts` tracks text hashes, and `src/sync/execute.ts` reconciles unchanged text in upload-only mode. Commit attachment B, lose the reply, then have another writer replace B with C without changing the text. Restart both sides and repeat after draft expiry. Recovery must not upload B over C. If the original outcome cannot be established, report uncertainty instead of replaying local files.

**Exit:** the real CLI, Obsidian plugin, browser and watch mode pass the agreed matrix. Two clients sharing a key cannot finish each other's drafts. Test a retry after local edits, after local reversion and after an uncertain commit; no duplicate versions or silent remote deletion. Verify deployment and downgrade order on a disposable site.

### V5. Restore release isolation and prove it without layers

`queries.read.sql` currently lets `AllLiveNoteAssets` look beyond the selected version; `AllLiveNotes` filters by current visibility. `internal/case/admin/createrelease/resolve.go` walks note views, not all layout sources. `cmd/server/main.go` exposes latest layouts. Use the same committed generation for notes, layouts, ownership, page cache and rendering. Test actual release switching through `internal/case/admin/makereleaselive/resolve.go`.

Before switching reads, inventory old inherited links and multiple same-path links. A strict join loses old inherited assets. A timestamp alone cannot reconstruct every historical release. Agree on handling ambiguity before conversion. Rehearse on a copy, compare observable content before and after, verify backup recovery and do not claim unverifiable history is exact.

**Stop gate before layers:** publish R1 with A, change only the attachment to B, change CSS, hide a path, publish R2, switch R1 → R2 → R1 after a restart. Verify exact bytes, layout, paths, permissions and `latest` throughout. Run the full suites and manual sync/rollback against both storage backends. Document user behavior in English and Russian. Do not start layer integration until this passes.

## Track 2 — read-only vault layers

The following steps describe a proposed design. Passing V5 is necessary but does not replace owner approval of the layer design.

### L1. Resolve the original tree before loading it

For each committed tree independently, discover ordinary `type: vaultlayer` notes at any path. Missing ZIP: inactive warning, auto-activate on arrival. Multiple ZIPs or invalid archive: layer error, no partial mount. Read root `manifest.json` (`id`, numeric `version`, `description`) and mount only `vault/`. No recursive declarations, extension allowlist, package installation or builder execution. A permitted declaration write can change the whole effective tree; do not silently add an installation gate.

Resolve whole files by descending priority, user vault at zero winning its tie, then normalized declaration path ascending for ZIP ties. Retain provenance. Only winners reach native loaders, including patches, validators and queries. Never persist virtual identities in history or release membership. Test renames, identical bytes with changed provenance, disable, edits underneath and independent rollback.

### L2. Serve resources and protect writes

Read local and S3 ZIPs selectively at mount time, not per request. Measure bytes, reads and peak memory on real storage. Verify consistency across range reads, malformed and oversized archives, duplicate and escaping paths, corrupt entries and cleanup. Decide resource budgets before processing untrusted input. Do not keep the entire compressed archive in memory. Keep the original ZIP downloadable under normal access rules.

Use the existing content-addressed asset path, exact filename and snapshot-specific ownership. Test cross-layer imports, public/private combinations, ranges, stale URLs and cache invalidation. Sync reads and edits only originals. SPA writes to ZIP winners fail even if a writable original exists underneath. Recheck the winner when writing. Test removal reveals the latest user edit and preserves user-created data.

### L3. Diagnostics, packaging and acceptance

Read-only admin diagnostics show each tree's declarations, status, manifest, ZIP hash, source order, winners, losers and tie reasons. Evaluate optional `trip2g vaultlayerpack`: extras first, manifest then contiguous `vault/`; ordinary ZIPs remain valid. Start with `docs/demo/_layouts/custom/` and `docs/_layouts/calls/`. Keep sources readable. Publish paired user docs only after examples work. No themes, URL installer or per-note priority in v1.

**Exit:** install by copying Markdown and ZIP, sync, open the real page, exercise a write, replace ZIP, publish, roll back, disable and compare the user vault. Include access and failure cases. Capture screenshots of visible results with one claim each and have an independent reviewer verify them.

## Evidence and limits

In a synthetic 50-file note followed by 50 replacements, per-file versioning produced 101 versions and 3,775 links. One completed snapshot per sync produced two versions and 100 links; both retained 100 objects. This measures history growth, not speed. The batch experiment used isolated database copies, a test HTTP adapter and a one-shot CLI. It did not establish a production draft design, real crash durability, S3 cleanup, or compatibility with every client. The alternative of per-file versions avoids coordinating an entire run but exposes intermediate states and fails the chosen atomicity requirement.
