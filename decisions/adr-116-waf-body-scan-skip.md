# ADR-116: `waf.body_scan` — opt-in, body-only scan exclusion by media type and by path

**Date**: 2026-12-02
**Issue**: [#1520](https://github.com/vibewarden/vibewarden/issues/1520)
**Status**: Accepted

---

## Context

`RuleSet.ScanRequest` (`internal/domain/waf/ruleset.go`) reads the first 8 KB of every
request body and evaluates it against every enabled rule category, regardless of
`Content-Type`. Raw binary bytes routinely contain byte sequences that match the
command-injection patterns (confirmed in the report: rule `cmdi-backtick`, category
`cmd_injection`), so `waf.mode: block` 403s legitimate uploads and is unusable on any
endpoint that accepts binary bodies.

Four facts from the current code shape the design:

1. **There is exactly one production caller of `ScanRequest`** —
   `internal/middleware/waf.go:98`. Everything else is tests and one benchmark comment.
   Widening the scan API is therefore cheap.
2. **`engine.exempt_paths` is a *full-request* exemption.** `WAFMiddleware` checks
   `ExemptPathMatcher.Matches(r.URL.Path)` and returns before scanning anything — query
   params, headers and body alike. It is also force-seeded with `/_vibewarden/*` by
   `NewExemptPathMatcher`. It cannot express "scan this request but not its body", and
   must not be reused for the new mechanism.
3. **The config → runtime path for WAF has five hops, all mechanical**:
   `config.WAFConfig` → `plugins/builtin.go` → `wafplugin.WAFEngineConfig` →
   `buildEngineHandlerJSON` (handler JSON wire format) → `caddy.WAFEngineHandler.Provision`
   → `middleware.WAFConfig`. `vibew eject` and the multi-site path consume the same
   `ports.CaddyHandler` JSON, so they inherit the feature with no extra wiring.
4. **The strict loader is reflection-driven** (`internal/config/strict.go` walks
   `mapstructure` tags on `*Config`), so new keys are accepted by `vibew validate` /
   `vibew bundle` as soon as the struct fields exist. *Semantic* validation of the new
   values is a separate, explicit addition — there is no `validateWAF` today.

The closest existing config precedent is `input_validation.path_overrides`
(`[]InputValidationPathOverrideConfig` with a `path` glob in `path.Match` syntax), not
`body_size.overrides` (which is a prefix string, not a glob). The media-type
normalization precedent is `middleware.ContentTypeValidation`, which uses
`mime.ParseMediaType` to strip `; charset=…` before comparison.

### Resolution of the PM's open questions

**OQ1 — `multipart/form-data` (flagged by the PM as blocking).** Resolved by design, not
by guessing, and no per-part parsing is needed. The two mechanisms in this ADR cover both
upload shapes:

- raw `application/zip` / `application/octet-stream` POST body → `skip_media_types`;
- `multipart/form-data` upload endpoint → a `skip_paths` entry for that path with
  `media_types` omitted, which skips body scanning for that path whatever the
  `Content-Type` is.

The reporter's scenario is resolved either way. Per-part inspection
(distinguishing a binary file part from a text field inside one multipart body) stays out
of scope: it would mean a streaming multipart parser in the hot path, and it is not needed
to unblock block mode. The cost is path granularity rather than part granularity for
multipart endpoints, which is the same granularity the user already accepts from
`exempt_paths`.

**OQ2 — default-on vs opt-in.** Opt-in. `waf.enabled` already defaults to `true`, so a
non-empty `skip_media_types` default would silently reduce body-scan coverage for every
existing project on upgrade. A security product must not quietly narrow a protection
during a patch upgrade. Default is `[]` for both keys; the recommended values are
documented in `vibewarden.reference.yaml`, `docs/configuration.md` and
`docs/troubleshooting.md` so the copy-paste fix is one search away.

**OQ3 — spoofed `Content-Type`.** Accepted and documented, not engineered around. Once a
media type is exempted, a client can set `Content-Type: application/zip` and put a
text payload in the body; query-param and header scanning still run, so the bypass is
body-only. This is strictly narrower than the bypass `exempt_paths` already grants, and
`skip_paths` lets a user confine it to the upload endpoint. Magic-byte sniffing is
explicitly out of scope (PM spec) — it would require buffering and would still be
defeatable by a polyglot payload.

**OQ4 — config shape.** New `waf.body_scan` block (below). Not an extension of
`exempt_paths`, whose semantics are frozen by the PM spec.

---

## Decision

Add an opt-in, body-only scan exclusion driven by a new `waf.body_scan` config block,
evaluated by a new immutable domain value object, and threaded through the existing
five-hop WAF config path. No detection rule, no `exempt_paths` semantic, and no
`maxBodyBytes` cap changes.

### Config surface

```yaml
waf:
  enabled: true
  mode: block
  body_scan:
    # Request bodies with these media types are never scanned, on any path.
    # Default: [] (every body is scanned — unchanged behaviour).
    skip_media_types:
      - application/zip
      - application/octet-stream
    # Narrower form: skip body scanning only on these paths.
    # media_types omitted or empty means "any media type on this path".
    skip_paths:
      - path: "/api/upload"
        media_types:
          - multipart/form-data
      - path: "/api/files/*"
```

Semantics — the body is **not** scanned when either:

- the request's media type (parameters stripped, lowercased) matches an entry in
  `skip_media_types`; or
- some `skip_paths` entry's `path` glob matches `r.URL.Path` **and** that entry's
  `media_types` is empty or contains the request's media type.

Everything else is unchanged: query parameters and the `Cookie` / `Referer` /
`User-Agent` headers are still scanned for every enabled category, on every request,
including requests whose body was skipped.

Media-type patterns accept an exact `type/subtype` or a subtype wildcard `type/*`
(e.g. `image/*`). Bare `*` and `*/*` are rejected by validation — they are
indistinguishable from "disable body scanning", which is what `waf.enabled: false`
or `exempt_paths` is for, and accepting them invites a one-character catastrophe.

Path patterns use stdlib `path.Match` syntax, identical to
`input_validation.path_overrides[].path` and `auth.scope_rules[].path`. `*` does not cross
a `/`, so `/api/upload/*` matches `/api/upload/a` but not `/api/upload/a/b`. Document the
real semantics for the new key; do **not** "fix" the (pre-existing, wrong) claim at
`vibewarden.reference.yaml:767` that a trailing `/*` does prefix matching — that is a
separate defect against `rate_limit.exempt_paths` and is out of scope here.

### Domain model changes

New value objects in `internal/domain/waf/bodyscan.go` (package `waf`, stdlib only —
`fmt`, `path`, `strings`):

```go
// BodyScanPathRule is the unvalidated, per-path input to NewBodyScanPolicy.
type BodyScanPathRule struct {
	Path       string   // path.Match glob, required
	MediaTypes []string // empty means "any media type on this path"
}

// BodyScanPolicy is an immutable value object that decides whether the request
// body is exempt from WAF rule evaluation. The zero value skips nothing.
type BodyScanPolicy struct { /* compiled patterns, unexported */ }

// NewBodyScanPolicy validates and compiles the policy. Returns an error for an
// invalid media-type pattern, a wildcard-everything pattern, an empty path, or
// an invalid path glob.
func NewBodyScanPolicy(skipMediaTypes []string, pathRules []BodyScanPathRule) (BodyScanPolicy, error)

// SkipBody reports whether body inspection must be skipped for a request to
// urlPath carrying the given raw Content-Type header value.
// An empty or unparseable contentType never matches a media-type pattern.
func (p BodyScanPolicy) SkipBody(urlPath, contentType string) bool

// AdvisoryMediaTypes returns the configured patterns that cover text-bearing
// media types (application/json, application/x-www-form-urlencoded,
// multipart/form-data, text/*). Callers log these once at startup.
func (p BodyScanPolicy) AdvisoryMediaTypes() []string
```

The zero value skipping nothing is load-bearing: it keeps `BodyScanPolicy{}` a safe
default everywhere and lets `ScanRequest` stay source-compatible.

Media-type **patterns** are parsed by an internal `parseMediaTypePattern` that splits on
`/`, requires exactly two non-empty parts, rejects `*` as the type, allows `*` as the
subtype, and lowercases both. Do **not** route patterns through `mime.ParseMediaType` —
its tolerance for `*` in a token is an implementation detail we should not depend on.
Incoming request headers *are* parsed with `mime.ParseMediaType`, matching
`middleware.ContentTypeValidation`, so `application/zip; boundary=…` normalizes to
`application/zip`.

New scan option in `internal/domain/waf/ruleset.go`:

```go
// ScanOptions tunes which parts of a request ScanRequest inspects.
type ScanOptions struct {
	// SkipBody omits body inspection entirely. The request body is left
	// untouched — it is not read, not buffered and not re-wrapped.
	SkipBody bool
}

// ScanRequestWithOptions is ScanRequest with explicit options.
func (rs RuleSet) ScanRequestWithOptions(r *http.Request, opts ScanOptions) ([]Detection, error)

// ScanRequest is ScanRequestWithOptions(r, ScanOptions{}) — scan everything.
func (rs RuleSet) ScanRequest(r *http.Request) ([]Detection, error)
```

Splitting policy evaluation (`BodyScanPolicy.SkipBody`) from scan execution
(`ScanOptions.SkipBody`) keeps `RuleSet` ignorant of config shape and lets the caller log
the skip decision once without re-deriving it.

### Ports

**None.** No new I/O boundary — this is pure request-path logic. `internal/ports/` is not
touched.

### Adapters

`internal/adapters/caddy/waf_engine_handler.go`:

- `WAFEngineHandlerConfig` gains `BodyScan WAFEngineHandlerBodyScanConfig \`json:"body_scan"\``
  with `SkipMediaTypes []string \`json:"skip_media_types"\`` and
  `SkipPaths []WAFEngineHandlerBodyScanPathConfig \`json:"skip_paths"\``
  (`Path string \`json:"path"\``, `MediaTypes []string \`json:"media_types"\``).
- `Provision` copies them into `middleware.WAFConfig`. `Provision` does **not** fail on an
  invalid pattern, but that path is unreachable from `vibewarden.yaml`: `config.Load` runs
  `Config.Validate`, so `vibewarden serve` refuses to start on a bad pattern (`dev`,
  `bundle` and `generate` do the same via `loadAndResolve`). The non-failing `Provision`
  matters only for handler JSON handed to Caddy directly — `vibew eject` output, a
  hand-edited Caddy config — where it must fail *closed* instead (see Error cases).

### Application service

**None.** There is no new use case, so `internal/app/` is not touched at all. Config
validation lives in `internal/config/`, consistent with `validateSidecar` /
`validateRateLimit`; request-path logic lives in `internal/middleware/`.

`internal/middleware/waf.go` — `WAFConfig` gains:

```go
// BodyScanSkipMediaTypes lists media-type patterns whose request body is never
// scanned, on any path. Empty means every body is scanned.
BodyScanSkipMediaTypes []string

// BodyScanSkipPaths lists per-path body-scan exclusions.
BodyScanSkipPaths []waf.BodyScanPathRule
```

`WAFMiddleware` compiles the policy once, outside the returned handler, next to the
existing `NewExemptPathMatcher` call and with the same fallback shape: on error, log
`slog.Error` and fall back to `waf.BodyScanPolicy{}` (scan everything). It then logs one
`slog.Warn` per entry returned by `AdvisoryMediaTypes()` so a user who exempts
`multipart/form-data` or `application/json` sees that choice in the boot log rather than
discovering it after an incident.

Per request, after the `exempt_paths` bypass and before the scan:

```go
skipBody := policy.SkipBody(r.URL.Path, r.Header.Get("Content-Type"))
if skipBody {
    logger.Debug("waf: body scan skipped", slog.String("path", r.URL.Path),
        slog.String("content_type", r.Header.Get("Content-Type")))
}
detections, err := rs.ScanRequestWithOptions(r, waf.ScanOptions{SkipBody: skipBody})
```

`Debug`, not `Warn`: this fires on every upload request and is a diagnostic, not an event.
No audit event and no `vibewarden_waf_detections_total` increment is emitted for a skipped
body — there is no detection to report, and the AI-readable event schema is unchanged
(`schema/v1/event.json` is not touched).

### Config layer

`internal/config/security_headers.go`:

```go
// WAFConfig
BodyScan WAFBodyScanConfig `mapstructure:"body_scan"`

type WAFBodyScanConfig struct {
	SkipMediaTypes []string                  `mapstructure:"skip_media_types"`
	SkipPaths      []WAFBodyScanPathConfig   `mapstructure:"skip_paths"`
}

type WAFBodyScanPathConfig struct {
	Path       string   `mapstructure:"path"`
	MediaTypes []string `mapstructure:"media_types"`
}
```

New `validateWAF(c *Config) []string` in the same file, registered in `Config.Validate()`.
It builds a `waf.BodyScanPolicy` via `NewBodyScanPolicy` and converts the error into
`vibew validate` / `vibew bundle` FAIL strings, so the config layer and the runtime use
exactly one definition of "valid" and cannot drift. Error strings are prefixed
`waf.body_scan.skip_media_types[i]` / `waf.body_scan.skip_paths[i].path` /
`…skip_paths[i].media_types[j]` to match the `body_size.overrides[%d]` convention.
`internal/config/config.go` adds two defaults:

```go
v.SetDefault("waf.body_scan.skip_media_types", []string{})
v.SetDefault("waf.body_scan.skip_paths", []WAFBodyScanPathConfig{})
```

`internal/config` importing `internal/domain/waf` is allowed and intended:
`security_headers.go` already imports `internal/domain/csp`, and the dependency direction
(config → domain, never the reverse) is the correct one for hexagonal layering.

### File layout

New files:

- `internal/domain/waf/bodyscan.go`
- `internal/domain/waf/bodyscan_test.go`

Modified files:

- `internal/domain/waf/ruleset.go` — `ScanOptions`, `ScanRequestWithOptions`, `ScanRequest` delegates
- `internal/domain/waf/ruleset_test.go` — skip-body cases, body-untouched assertion
- `internal/middleware/waf.go` — `WAFConfig` fields, policy compile, per-request skip
- `internal/middleware/waf_test.go` — behavioural + regression-guard tests
- `internal/adapters/caddy/waf_engine_handler.go` — handler JSON fields, `Provision` wiring
- `internal/adapters/caddy/waf_engine_handler_test.go`
- `internal/plugins/waf/config.go` — `WAFEngineConfig.BodyScan`
- `internal/plugins/waf/plugin.go` — `engineHandlerConfig.BodyScan` in `buildEngineHandlerJSON`
- `internal/plugins/waf/plugin_test.go`
- `internal/plugins/builtin.go` — map `cfg.WAF.BodyScan` into `wafplugin.WAFEngineConfig`
- `internal/plugins/catalog.go` — two `ConfigSchema` rows for the `waf` entry
- `internal/config/security_headers.go` — config structs + `validateWAF`
- `internal/config/security_headers_test.go` — `validateWAF` table
- `internal/config/config.go` — defaults + `validateWAF` registration
- `vibewarden.reference.yaml` — `body_scan` block in the `waf` section
- `llms-full.txt` — `waf.body_scan.*` rows in the `### waf` section (~line 694)
- `docs/configuration.md` — `waf.body_scan` subsection + table rows (~line 436)
- `docs/troubleshooting.md` — "binary upload returns 403" entry pointing at `body_scan`
- `CHANGELOG.md` — `### Fixed` entry under `[Unreleased]`

Explicitly **not** touched: `internal/ports/`, `internal/app/`, `schema/v1/event.json`,
`internal/cli/cmd/add_waf.go` (the new block is advanced, opt-in tuning — `vibew add waf`
stays a minimal enable), `internal/domain/waf/builtin.go` (no rule changes),
`internal/middleware/exempt_paths.go`.

### Sequence

1. `vibew validate` / `vibew bundle` → `config.LoadStrict` accepts `waf.body_scan.*`
   (reflection over `mapstructure` tags) → `Config.Validate` → `validateWAF` →
   `waf.NewBodyScanPolicy` → FAIL rows on a bad pattern or glob.
2. `vibewarden serve` → `config.Load` → `plugins.RegisterBuiltins` copies
   `cfg.WAF.BodyScan` into `wafplugin.WAFEngineConfig.BodyScan`.
3. `wafplugin.Plugin.ContributeCaddyHandlers` → `buildEngineHandlerJSON` emits
   `{"handler":"vibewarden_waf_engine","config":{…,"body_scan":{…}}}` at priority 25.
4. Caddy unmarshals it into `WAFEngineHandler.Config`; `Provision` builds the rule set and
   calls `middleware.WAFMiddleware` with the new `WAFConfig` fields.
5. `WAFMiddleware` compiles `BodyScanPolicy` once (fallback to zero value + `slog.Error` on
   failure) and emits one `slog.Warn` per advisory media type.
6. Request arrives. `exempt_paths` matcher runs first — a match still bypasses everything,
   unchanged.
7. `policy.SkipBody(r.URL.Path, r.Header.Get("Content-Type"))` → `skipBody`; `Debug` log
   when true.
8. `rs.ScanRequestWithOptions(r, ScanOptions{SkipBody: skipBody})` — query params and the
   three headers are evaluated exactly as before; the body branch is entered only when
   `!SkipBody`.
9. Detections (if any) flow through the unchanged category filter → metric → audit event →
   403 (block) or log-and-continue (detect).
10. `next.ServeHTTP` — on the skip path the body reaches the body-size handler
    (priority 45) and the upstream as the original `io.ReadCloser`.

### Error cases

| Case | Handling |
|---|---|
| Invalid media-type pattern (`applicationzip`, `/zip`, `zip/`) | `NewBodyScanPolicy` error → `vibew validate`/`bundle` FAIL naming `waf.body_scan.skip_media_types[i]`; `vibewarden serve` also refuses to start, since `config.Load` runs `Config.Validate`. The `slog.Error` + zero policy (full scanning) fallback in `WAFMiddleware` is reachable only from handler JSON given to Caddy directly (`vibew eject` output, hand-edited config) |
| `*` or `*/*` as a media-type pattern | Rejected by validation; message points at `waf.enabled: false` / `exempt_paths` as the intended tool |
| Empty `skip_paths[i].path` | Validation error `waf.body_scan.skip_paths[i].path is required` |
| Invalid path glob (`[`) | `path.Match` error surfaced as a validation error |
| Request `Content-Type` absent | Media type is `""`; never matches a media-type pattern. Body is scanned unless a `skip_paths` entry with empty `media_types` matches. Fail closed |
| Request `Content-Type` unparseable | `mime.ParseMediaType` error → treated as no match → body scanned. Fail closed |
| Text-bearing media type exempted (`multipart/form-data`, `application/json`, `application/x-www-form-urlencoded`, `text/*`) | Honoured, but one `slog.Warn` per entry at middleware construction. Not an error — it is a legitimate choice for a multipart upload endpoint |
| Body read deadline (the existing 408 path) | Unreachable for a skipped body, because the body is never read by the WAF. Downstream handlers see the stall instead. Acceptable: a skipped body was never the WAF's business |
| All categories disabled + `body_scan` configured | No interaction; the existing `buildEnabledRules` fallback is untouched |

### Test strategy

Unit, table-driven, no testcontainers and no new integration tag.

- `internal/domain/waf/bodyscan_test.go` — `NewBodyScanPolicy` validation matrix (valid,
  each error case above, `*`/`*/*` rejection); `SkipBody` matrix (exact match,
  `; charset=`/`; boundary=` parameter stripping, uppercase header, `image/*` wildcard,
  no match, absent header, unparseable header, path glob hit/miss, path + media-type
  conjunction, `media_types` empty = any, zero-value policy skips nothing);
  `AdvisoryMediaTypes`.
- `internal/domain/waf/ruleset_test.go` — `ScanRequestWithOptions{SkipBody:true}` returns
  no `LocationBody` detections but still returns query-param and header detections for the
  same request; and **asserts `r.Body` is byte-identical and fully readable afterwards**,
  including a body larger than the 8 KB cap. `ScanRequest` keeps its existing behaviour
  (the existing tests must pass unmodified — that is the compatibility proof).
- `internal/middleware/waf_test.go` — the two PM-mandated behavioural tests, as one
  table-driven pair against the same `httptest` handler: block mode + `body_scan`
  configured + a body containing the `cmdi-backtick` pattern under
  `Content-Type: application/zip` → non-403, upstream reached, upstream reads the exact
  body bytes; the identical request with no `body_scan` config → 403 `waf_blocked`. Plus:
  an attack in a **query param** on a path whose body is skipped still 403s (proves
  body-only scoping), and an invalid pattern list falls back to full scanning (fail
  closed).
- `internal/config/security_headers_test.go` — `validateWAF` error-string table.
- `internal/plugins/waf/plugin_test.go` — `buildEngineHandlerJSON` round-trips `body_scan`
  into the handler JSON; absent config emits empty/omitted lists, not `null`-shaped
  surprises.
- `internal/adapters/caddy/waf_engine_handler_test.go` — `Provision` from handler JSON,
  then one behavioural request proving the skip reached the middleware.
- Check `internal/app/eject/eject_test.go` and
  `internal/adapters/caddy/multisite_config_test.go` for assertions over the
  `vibewarden_waf_engine` handler JSON and update them if they compare whole maps.
- Coverage: all new logic is in `internal/domain/waf` and `internal/middleware`, keeping
  the 80 % domain/app target intact.

### New dependencies

**None.** `mime`, `path`, `strings`, `fmt` are stdlib. No license review required.

---

## Consequences

- `block` mode becomes usable on upload endpoints, which was the point. The feature is
  opt-in, so no existing project's security posture changes on upgrade — the trade-off is
  that the reporter (and every future user with the same problem) must find and apply the
  config, which is why `docs/troubleshooting.md` gets a symptom-first entry rather than
  only `docs/configuration.md` getting a reference row.
- A documented body-only bypass now exists: `Content-Type: application/zip` on an exempted
  media type or path skips body inspection. Query params and headers are still scanned,
  `skip_paths` confines it, and this is strictly narrower than `exempt_paths`. Recorded
  here as accepted, consistent with OQ3.
- The WAF handler JSON gains a `body_scan` object. Old configs omit it and decode to the
  zero value, which skips nothing — forward- and backward-compatible.
- `RuleSet` now has two scan entry points. `ScanRequest` is retained as the simple form on
  purpose: it keeps ~20 domain tests and the benchmark untouched and gives the zero-policy
  case an obvious spelling. If a third option ever appears, `ScanOptions` absorbs it
  without another method.
- Multipart upload endpoints are handled at path granularity, not part granularity. If a
  user needs "scan the text fields of this multipart body but not the file part", that is a
  follow-up requiring a streaming multipart parser in the hot path, and it should be its
  own issue with its own ADR.
- `vibew add waf` still emits only the minimal enable block, so the new keys are
  discoverable through the reference YAML and docs rather than through scaffolded config.
  That is deliberate (artifact policy: no commented-out stanzas in generated artifacts).
