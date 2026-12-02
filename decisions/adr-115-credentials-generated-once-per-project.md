# ADR-115: Credentials are generated once per project and rotated only on request — supersedes ADR-009 requirement 2

**Date**: 2026-12-02
**Issue**: [#1538](https://github.com/vibewarden/vibewarden/issues/1538)
**Status**: Accepted
**Supersedes**: ADR-009 requirement 2 only (requirements 1, 3, 4, 5 stand unchanged)

---

## Context

ADR-009 requirement 2 reads: *"Every `vibewarden generate` run creates fresh random
credentials — no hardcoded defaults."* The implementation honours it literally:
`internal/adapters/credentials/generator.go` always returns new random values and
`internal/app/generate/service.go` (credential block, ~line 157-176) writes both
`.credentials` and `.env` unconditionally on every `Generate` call.

`vibew dev`, `vibew generate` and `vibew obs up` all call `Generate` into
`.vibewarden/generated`, but the `kratos-db` named Docker volume survives across runs
and Postgres only honours `POSTGRES_PASSWORD` when it initialises an *empty* data
directory. So the second `vibew dev` in any project writes a password the database does
not have:

- `kratos-migrate` fails with `password authentication failed for user "kratos"`
  (SQLSTATE 28P01),
- `docker compose up -d` blocks on the `service_completed_successfully` dependency and
  `vibew dev` sits silent for several minutes,
- the only recovery documented today (`vibew down -v --yes`) destroys every local
  identity and session.

#1436 shipped the *diagnosis* for exactly this signature (`internal/app/ops/kratos_migrate_diag.go`,
the `vibew doctor` "Kratos DB credentials" check, `docs/troubleshooting.md`) and
explicitly deferred the behaviour fix because it needs an ADR-009 amendment. #1538 is
that follow-up. Reproduced on `main` 6d269b5 during the v0.22.0 pre-release smoke;
scheduled for v0.24.0.

Requirement 2 was written for a world where `generate` produced a throwaway artifact.
It is wrong for a long-lived local dev stack: the credential lifetime must match the
lifetime of the state the credential protects (the `kratos-db` volume), not the lifetime
of a CLI invocation.

### ADR mechanics (PM open question 1)

`decisions/README.md` states ADRs are immutable and that supersession is recorded by a
*new* ADR plus an index note (the ADR-079 → ADR-083 precedent). ADR-009 is therefore not
rewritten. This ADR supersedes requirement 2 alone; a one-line supersession note is added
under ADR-009's status banner and to its index row, matching the ADR-079 pattern.

---

## Decision

Credentials are **project state**, not per-run output:

1. `Generate` **reads `.credentials` first** and reuses every field that is already
   populated. It generates values only for fields that are missing or empty (missing
   file, or a partially written / hand-truncated file).
2. A new explicit opt-in, `--rotate-credentials` on `vibew generate` and `vibew dev`,
   forces fresh values for **all** fields and prints the `vibew down -v --yes`
   consequence.
3. `vibew down -v` (and the equivalent `vibew dev --rebuild --volumes`) deletes
   `.vibewarden/generated/.credentials` and `.vibewarden/generated/.env` alongside the
   named volumes, so the credential files and the volume they match are destroyed
   together and the next run starts from one consistent state.

ADR-009 requirement 2 becomes: **"Credentials are generated once per project and rotated
only on request."** Requirements 1, 3, 4, 5 are untouched: no new secret surface in
`.env`, `.credentials` stays mode 0600 and gitignored, `seed-secrets.sh` still seeds
OpenBao from `.credentials`, and prod-profile generation behaviour is unchanged.

Rotation is modelled as a **one-shot step that runs before generation**, never as a flag
read inside `Generate`. This is deliberate: `vibew dev --watch` calls `Generate` again on
every config change, so a stateful "rotate" flag on the generate service would reproduce
the exact bug this ADR fixes, one rotation per keystroke-save.

No config-schema change (`vibewarden.yaml` gains nothing). No new dependency.

### Domain model changes

`internal/domain/generate/credentials.go` gains pure behaviour on the existing
`GeneratedCredentials` value object — no new entity, no I/O, no new imports:

```go
// RequiredCredentialFields lists the .credentials fields that must be non-empty
// for a generated stack to boot.
// (unexported-field-name-free: used for reporting, e.g. "POSTGRES_PASSWORD")

// MissingFields returns the dotenv key names of the fields that are empty.
// A nil receiver reports every field as missing.
func (c *GeneratedCredentials) MissingFields() []string

// IsComplete reports whether every required field is populated.
func (c *GeneratedCredentials) IsComplete() bool

// MergeCredentials returns a value object that keeps every non-empty field of
// existing and fills the empty ones from fresh, together with the dotenv key
// names of the fields taken from fresh. Both inputs are left unmodified;
// a nil existing yields a copy of fresh with every field reported as filled.
func MergeCredentials(existing, fresh *GeneratedCredentials) (*GeneratedCredentials, []string)
```

`MergeCredentials` is the whole reuse decision expressed as a pure function — field-level,
table-testable, zero filesystem involvement. The app service only does I/O around it.

The five required fields are `POSTGRES_PASSWORD`, `KRATOS_SECRETS_COOKIE`,
`KRATOS_SECRETS_CIPHER`, `GRAFANA_ADMIN_PASSWORD`, `OPENBAO_ROOT_TOKEN`.

### Ports (interfaces)

`internal/ports/credentials.go` gains one port; `CredentialGenerator` and
`CredentialStore` are unchanged (the existing `Read`/`Write` pair is the right seam —
`.credentials` is dotenv and `Store.Read` already parses it, so PM open question 3 is
answered with "no new store API, merge in the domain layer"):

```go
// CredentialRotator forces a fresh set of credentials for a generated stack.
// Implemented by the generate application service and consumed by the dev
// service so that rotation happens exactly once, before any generation.
type CredentialRotator interface {
    // RotateCredentials replaces every stored credential with a freshly
    // generated value under outputDir. It is the only operation that
    // intentionally discards existing credentials.
    RotateCredentials(ctx context.Context, outputDir string) error
}
```

`ports.ConfigGenerator.Generate` keeps its current signature. Threading a transient CLI
flag through `GeneratorInput` was rejected: that DTO is config-derived and shared by
`vibew bundle` and `vibew obs up`, which must not grow a rotation knob.

### Adapters

No new adapter, and no change to `internal/adapters/credentials/generator.go`.
`internal/adapters/credentials/store.go` changes only in its file header comment, which
currently tells the user "Re-run 'vibewarden generate' to regenerate with fresh values" —
that sentence becomes false and must point at `--rotate-credentials` instead.

### Application services

**`internal/app/generate/service.go`** — replace the unconditional credential block with
read → merge → write:

```
if s.credGen != nil && s.credStore != nil {
    existing, err := s.credStore.Read(ctx, outputDir)
    if err != nil && !errors.Is(err, fs.ErrNotExist) {
        return fmt.Errorf("reading existing credentials: %w", err)
    }
    if existing != nil && existing.IsComplete() {
        creds = existing
    } else {
        fresh, err := s.credGen.Generate(ctx)   // called only when something is missing
        ...
        creds, filled = generatedomain.MergeCredentials(existing, fresh)
        slog.Info("generated missing credentials", "fields", filled)
    }
    // always write both files with the resolved values
    s.credStore.Write(ctx, creds, outputDir)
    os.WriteFile(filepath.Join(outputDir, ".env"), envContent, permConfig)
}
```

`Write` and the `.env` write stay unconditional so that a deleted or truncated `.env` is
repaired and so the two files cannot drift; when nothing changed the bytes are identical,
which keeps `vibew bundle` determinism intact.

`Service` also gains the rotation entry point:

```go
// RotateCredentials implements ports.CredentialRotator.
func (s *Service) RotateCredentials(ctx context.Context, outputDir string) error
```

It generates a fresh set and writes `.credentials` via `s.credStore`. It does **not**
write `.env`: the `Generate` call that always follows rewrites `.env` from the rotated
file. When `credGen`/`credStore` are nil it returns a non-nil error — silent no-op
rotation would be a security-relevant lie.

**`internal/app/ops/dev.go`** — `DevService` gains an optional
`credRotator ports.CredentialRotator` field with `WithCredentialRotator(...)`, and
`DevOptions` gains `RotateCredentials bool`. `Run` performs rotation **once**, between the
Let's Encrypt warning block (dev.go:165) and `resolveComposeFile` (dev.go:168):

```
if opts.RotateCredentials {
    if s.credRotator == nil { return error }
    print the rotation warning block
    s.credRotator.RotateCredentials(ctx, generatedOutputDir)
}
```

`watchLoop` is **not** touched — regeneration inside the watch loop must never rotate.

**`internal/app/ops/down.go`** — after a successful `compose.Down` with
`opts.Volumes == true`, delete the two credential files via a new shared helper in the
same package:

```go
// removeGeneratedCredentialFiles deletes .credentials and .env from
// generatedOutputDir and returns the names it actually removed.
// A missing file is not an error.
func removeGeneratedCredentialFiles() ([]string, error)
```

Direct `os.Remove` in the ops app layer follows the established convention in this
package (`down.go` already calls `os.Stat`, `dev.go` calls `os.Stat`/`os.WriteFile`); a
new filesystem port for two deletions is not justified. The early "nothing was generated
here" return (down.go:73) is left untouched — no compose file means no deletion, so
`vibew down -v` in an unrelated directory never removes files.

**`internal/app/ops/rebuild.go`** — `Rebuild` calls the same helper after its
`compose.Down(..., Volumes: opts.RebuildVolumes)` when `RebuildVolumes` is true, so the
two volume-destroying paths behave identically. `Rebuild` then calls `Run`, whose
`Generate` recreates both files, so the user never observes a missing-credentials state.

#### Deletion is unconditional under `-v` (PM open question 4)

No second flag and no second prompt. `-v` already means "destroy the state these
credentials unlock" and is already gated by the existing y/N confirmation plus
`--yes`/non-TTY rule. The confirmation prompt text and the summary line are extended to
name the files, so the behaviour is disclosed at the point of action:

```
Delete all volume data, .credentials and .env? [y/N]
...
Stopped 5 containers and removed 3 volumes. Deleted .credentials and .env —
the next 'vibew dev' generates fresh credentials.
```

### CLI surface

`--rotate-credentials` (bool, default false) on `vibew generate` and `vibew dev`.
Rotation needs no prompt: the flag *is* the opt-in, and prompting would break
non-interactive use. All rendered text is bracket-free because every token is literal and
runnable, per the cross-LLM literal-vs-template rule.

`vibew generate --rotate-credentials` only rewrites files — it starts nothing — so its
block can legitimately defer the volume removal to the next start:

```
Rotating credentials: all values in .vibewarden/generated/.credentials are being replaced.

  The kratos-db volume still holds the previous Postgres password, so Kratos
  migration will fail until the volume is removed. Run this before the next start
  (destroys local auth data: users, sessions):

    vibew down -v --yes

  It deletes the rotated .credentials and .env along with the volume, so the next
  'vibew dev' generates a matching set.
```

`vibew dev` is starting the stack in the same invocation, so the same text would
contradict the command the user just ran, and rotating in place could only end in the
`kratos-migrate` authentication failure this ADR exists to remove. `vibew dev` therefore
splits the two cases:

- **Project with a vibew-managed `kratos-db`** (`auth.mode: kratos`, not external, no
  `database.external_url` — the existing `localKratosMigrateService` predicate) and the
  run does **not** remove volumes: `Run` **refuses** before any Docker call with
  `ErrRotateNeedsVolumeRemoval` and names the one sequence that works:

  ```
  Rotate the credentials and remove the volume in one run (destroys local auth data: users, sessions):

      vibew dev --rebuild --volumes --rotate-credentials

    or: vibew down -v --yes && vibew dev
  ```

  Refusing was chosen over having `vibew dev --rotate-credentials` silently remove the
  volume itself: implicit destruction of local identities behind a flag that says
  "rotate credentials" is worse than an error that names the destructive command.

- **Otherwise** (`--rebuild --volumes` removed the volume and the stale files earlier in
  the same run, or the project runs no vibew-managed `kratos-db` at all): rotation
  proceeds and prints the dev notice, which states which of the two applied instead of
  telling the user to run anything.

`vibew dev --rebuild --volumes --rotate-credentials` is therefore the documented
one-command rotation path and is spelled out in `vibew dev --help`, `docs/troubleshooting.md`
and `llms-full.txt`. Ordering inside that path is fixed by `Rebuild`: `compose down -v` →
delete `.credentials`/`.env` → rotate → generate → `compose up`. `--rotate-credentials`
still combines legally with `--watch` (rotate once, then watch) on a project without a
managed `kratos-db`. No new mutual exclusions.

**`vibew bundle`** drives the same generator, so the reuse behaviour reaches its output
directory too (see Consequences). Its existing `--overwrite` flag, which already means
"treat this as a first run" for `.env`, now also rotates the credentials behind that
`.env` — otherwise the two halves of one flag would disagree and `--overwrite` would ship
the previous secrets inside a file it just advertised as replaced. Bundling into a fresh
`--output` directory is the other way to obtain an independent set. No new flag.

### File layout

No new production files. Changed files:

| Path | Change |
|---|---|
| `internal/domain/generate/credentials.go` | add `MissingFields`, `IsComplete`, `MergeCredentials` (pure) |
| `internal/domain/generate/credentials_test.go` | **new** — table tests for the three additions |
| `internal/ports/credentials.go` | add `CredentialRotator` |
| `internal/app/generate/service.go` | read-merge-write credential block; add `RotateCredentials` |
| `internal/app/generate/service_test.go` | reuse / partial-fill / rotation cases |
| `internal/app/ops/dev.go` | `credRotator` field, `WithCredentialRotator`, `DevOptions.RotateCredentials`, one-shot rotation in `Run` |
| `internal/app/ops/dev_test.go` | rotation called once; never called from `watchLoop` |
| `internal/app/ops/down.go` | `removeGeneratedCredentialFiles`, prompt + summary text |
| `internal/app/ops/down_test.go` | deletion on `-v`, no deletion without `-v`, missing files tolerated |
| `internal/app/ops/rebuild.go` | same helper on the `--volumes` branch |
| `internal/app/ops/kratos_migrate_diag.go` | root-cause wording no longer says "every run regenerates" |
| `internal/app/ops/kratos_migrate_diag_test.go` | pinned-string updates |
| `internal/adapters/credentials/store.go` | file-header comment points at `--rotate-credentials` |
| `internal/cli/cmd/generate.go` | `--rotate-credentials` flag, warning block, rotate-then-generate |
| `internal/cli/cmd/dev.go` | `--rotate-credentials` flag, `WithCredentialRotator(generator)`, help text for the one-command rotation path |
| `internal/cli/cmd/down.go` | `-v` long description + flag help name the deleted credential files |
| `internal/app/bundle/bundle.go` | rotate credentials on `--overwrite`; correct the `.env`-snapshot rationale |
| `internal/app/bundle/bundle_credentials_test.go` | **new** — reuse / `--overwrite` rotation / fresh-output-dir semantics |
| `internal/cli/cmd/dev_rebuild_test.go`, `internal/cli/cmd/down_test.go` | flag/behaviour coverage |
| `test/integration/dev_credentials_test.go` | **new** — the acceptance integration test |
| `docs/troubleshooting.md` | rewrite the credential-mismatch section for the rotation-only case |
| `docs/reference/cli.md` (and any `vibew dev`/`vibew down`/`vibew generate` reference pages) | document the flag and the new `-v` deletion |
| `CHANGELOG.md` | `### Fixed` entry + upgrade note |

### Sequence

Second `vibew dev` in a project that already booted once:

1. `NewDevCmd` loads config, builds the generate service, wires it as both
   `ConfigGenerator` and `CredentialRotator`.
2. `DevService.Run` sees `RotateCredentials == false` and skips rotation.
3. `resolveComposeFile` → `Generate(ctx, input, ".vibewarden/generated")`.
4. `Store.Read` returns the existing five values; `IsComplete()` is true.
5. `credGen.Generate` is **not** called. `Write` rewrites byte-identical `.credentials`;
   `.env` is rewritten with the same values.
6. Compose starts; `kratos-db` password matches the volume; `kratos-migrate` exits 0;
   users and sessions survive.

`vibew dev --rotate-credentials` on a project with a vibew-managed `kratos-db`:

1. `Run` reaches the one-shot rotation step and sees that this run removes no volumes.
2. It returns `ErrRotateNeedsVolumeRemoval` naming
   `vibew dev --rebuild --volumes --rotate-credentials`. Nothing is written, nothing is
   started, `.credentials` is untouched.

`vibew dev --rebuild --volumes --rotate-credentials`:

1. `Rebuild` runs `compose.Down(Volumes: true)`, so the `kratos-db` volume and its
   password are gone, then `removeGeneratedCredentialFiles` deletes `.credentials` and
   `.env`.
2. `Rebuild` calls `Run`, whose rotation step now has volumes removed: it prints the dev
   notice and writes five fresh values to `.credentials`.
3. `Generate` reads the rotated file, finds it complete, reuses it, writes `.env`.
4. Compose starts; `kratos-db` initialises an empty volume with the new password;
   `kratos-migrate` exits 0. The #1436 diagnostic stays wired as the safety net for any
   other cause of mismatch (a hand-edited file, a restored volume).

`vibew down -v --yes`:

1. Compose file exists, `Yes` short-circuits the prompt.
2. `compose.Down(Volumes: true)` removes containers and volumes.
3. `removeGeneratedCredentialFiles` deletes `.credentials` and `.env`.
4. Summary names the deleted files. Next `vibew dev` generates a full fresh set against
   an empty volume.

### Error cases

| Case | Handling |
|---|---|
| `.credentials` missing | `fs.ErrNotExist` from `Store.Read` is not an error — generate all five fields (first-run path) |
| `.credentials` present, some fields empty | fill only the empty fields via `MergeCredentials`; `slog.Info` the filled key names (never the values) |
| `.credentials` unreadable (permissions, I/O) | wrap and fail: `reading existing credentials: %w`. Never silently rotate — silent rotation is the bug |
| `.credentials` holds only the deprecated `OPENBAO_DEV_ROOT_TOKEN` | `Store.Read` already maps it to `OpenBaoProdToken`, so the set counts as complete and `Write` normalises it to `OPENBAO_ROOT_TOKEN` |
| `--rotate-credentials` with no generator/store wired | return an error; never a silent no-op |
| `crypto/rand` failure during rotation | wrap and fail before writing; the old file is left intact |
| `.credentials` write fails during rotation | wrap and fail; `Generate` is not reached, `.env` still holds the previous values (consistent with the volume) |
| `os.Remove` on `down -v` returns `fs.ErrNotExist` | tolerated, file simply not listed in the summary |
| `os.Remove` fails for another reason | report it on the summary line as a warning; `vibew down` still exits 0 — the volumes are already gone and failing the command would strand the user |
| Pre-upgrade projects whose volume and `.credentials` already mismatch | not auto-healed; the #1436 diagnostic fires and the documented recovery applies. Called out in the CHANGELOG upgrade note |

### Test strategy

**Unit, domain** (`internal/domain/generate/credentials_test.go`, pure, no I/O): table
tests for `MissingFields` (none / one / all / nil receiver), `IsComplete`, and
`MergeCredentials` (existing complete → fresh unused; existing partial → only empty fields
filled and reported; existing nil → all filled; inputs not mutated).

**Unit, app** (`internal/app/generate/service_test.go`, fake `CredentialGenerator` with a
call counter + real `Store` on `t.TempDir()`):
- two `Generate` runs produce identical `.credentials` and identical `.env`;
- generator call count is 0 on the second run;
- a `.credentials` missing one key keeps the other four byte-identical;
- a `Read` error that is not `fs.ErrNotExist` aborts with no write;
- `RotateCredentials` changes all five values and the following `Generate` reuses them;
- `.env` still contains no value absent from `.credentials` (ADR-009 req. 1 guard);
- `.credentials` is still mode 0600 after a reuse run (req. 3 guard);
- the existing `TestGenerate_Integration_FreshCredentialsPerRun`-style test asserting
  per-run rotation must be **inverted** and renamed — it encodes the old requirement.

**Unit, ops** (`internal/app/ops/dev_test.go`, `down_test.go`, `rebuild_test.go`, fake
rotator with a call counter): rotation runs exactly once for `--rotate-credentials`; never
runs without the flag; never runs from a watch-loop regeneration; `down -v` deletes both
files and prints them; `down` without `-v` leaves them; deletion is skipped on the
no-compose-file early return; aborted confirmation deletes nothing;
`--rebuild --volumes` deletes, `--rebuild` alone does not.

The rotation *ordering* is pinned too, because a sequence the CLI recommends but that
cannot work is the defect this ADR removes: a rotation on a managed-`kratos-db` project
without volume removal returns `ErrRotateNeedsVolumeRemoval` and touches nothing, and on
`--rebuild --volumes --rotate-credentials` the fake rotator records, at the moment it is
called, that `compose.Down` has already run, that the stale `.credentials` is already
gone, and that `Generate` has not run yet.

**Unit, bundle** (`internal/app/bundle/bundle_credentials_test.go`, real generator +
credential adapters on `t.TempDir()`): a plain re-bundle into one output directory changes
no credential value and `.env` agrees with `.credentials`; `--overwrite` changes all five
and `.env` follows; two empty output directories yield independent sets.

**Integration** (`test/integration/dev_credentials_test.go`, `//go:build integration`,
skips when `docker`/`vibew` are absent, mirroring `test/integration/down_test.go`) — the
acceptance test from the issue: scaffold a temp project, `vibew dev`, make an unrelated
`vibewarden.yaml` edit, `vibew dev` again, then assert (a) `kratos-migrate` exited 0 on
the second run, (b) `vibew doctor` reports the "Kratos DB credentials" check passing,
(c) `POSTGRES_PASSWORD` is unchanged between runs. Teardown with `vibew down -v --yes`.
A second case in the same file covers the rotation path end to end: `vibew dev
--rotate-credentials` on a Kratos project exits non-zero and names the one-command path
with `.credentials` untouched, and `vibew dev --rebuild --volumes --rotate-credentials`
then starts cleanly with a changed `POSTGRES_PASSWORD` and `kratos-migrate` exiting 0.

Nothing is mocked that touches real credential bytes: the domain merge is pure, the store
is exercised against a temp dir, and only the generator (entropy source) and the rotator
port are faked.

### New dependencies

None. Standard library only (`crypto/rand`, `errors`, `io/fs`, `os`, `log/slog`), all
already imported in the touched packages. No license review required.

---

## Consequences

**Positive**
- The reported bug disappears for the common path: repeated `vibew dev`, `vibew generate`
  and `vibew obs up` no longer invalidate the `kratos-db` volume, so local users and
  sessions survive config iteration. `vibew obs up` is fixed by the same change —
  it rotated credentials on a *running* stack, which was the same defect through a
  different command.
- Partial `.credentials` files self-heal field-by-field instead of forcing a full rotation.
- `seed-secrets.sh` writes the real OpenBao root token back into `.credentials` in prod
  mode (see `GeneratedCredentials.OpenBaoProdToken`); `Generate` no longer clobbers that
  write-back.
- `vibew bundle` improves in the same way as `vibew dev`, because it drives the same
  generator: re-bundling into the same output directory keeps the credentials already
  there, so a remote host that preserved its Postgres volume across deploys keeps
  authenticating. Two bundles from one output directory are also that much closer to
  byte-identical.
- Secret hygiene: `down -v` stops leaving a `.credentials`/`.env` pair behind for a stack
  that no longer exists.

**Negative / trade-offs**
- A long-lived local project now keeps one credential set indefinitely. Acceptable: these
  are localhost-only dev secrets in a 0600 gitignored file, and rotation is one flag away.
  Production credentials live in OpenBao and are unaffected.
- `vibew down -v` becomes destructive in a second dimension. After it, `vibew secret get`
  finds nothing until the next `generate` — documented in the summary line and the docs.
- Upgrading projects that are *already* in the broken state are not auto-repaired; they
  need one `vibew down -v --yes`. Documented as an upgrade note.
- `vibew bundle` inherits the reuse behaviour whether or not that was the intent of the
  PM scoping: its output directory is only `MkdirAll`-ed, never removed, so the second
  bundle into `.vibewarden/deploy/<env>/` finds the first bundle's `.credentials` and
  reuses it. Two consequences, both accepted rather than deferred: `vibew bundle` no
  longer rotates per run, and two bundles taken from one output directory would ship the
  **same** Postgres/Kratos/Grafana/OpenBao secrets to two different hosts. The second is
  why `--overwrite` rotates (see CLI surface) and why a fresh `--output` directory still
  yields an independent set; both are pinned by tests in `internal/app/bundle/`. What
  remains out of scope is the *remote* recovery story: a host whose Postgres volume was
  initialised by a bundle that has since been `--overwrite`-rotated still needs its
  volume removed by hand, and `vibew` has no remote equivalent of `down -v`.
- `.env` is still written at 0644 while containing secrets — pre-existing on `main`, not
  introduced or widened here, and now cleaned up by `down -v`. Tightening it to 0600 is a
  separate one-line change and a separate issue.
