package templates_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/config/templates"
)

// devComposePath points at the repo-root docker-compose.yml used for local
// development. Go runs tests with the package directory as the working
// directory, so the path is relative to internal/config/templates.
//
// This file is the one Dependabot actually parses (docker-compose ecosystem,
// root directory — the docker ecosystem does not fetch compose files), which
// makes it the upstream-tracking reference for every image the templates also
// pin.
const devComposePath = "../../../docker-compose.yml"

// internalRoot points at the repo's internal/ tree, walked by
// TestIntegrationTestImagePins_MatchDevCompose. Same relative-path rule as
// devComposePath: the working directory is internal/config/templates.
const internalRoot = "../../../internal"

// springBootDockerfilePath points at the Spring Boot example's multi-stage
// Dockerfile, whose two stages must share a Java major. Same relative-path
// rule as devComposePath.
const springBootDockerfilePath = "../../../examples/spring-boot/Dockerfile"

// imagePinRe captures the name and tag of a `image: <name>:<tag>` line in a
// compose file or compose template, plus the trailing comment if there is one.
// Templated references such as `image: {{ .SidecarImage }}` and
// `image: ${VIBEWARDEN_APP_IMAGE:-...}` do not match, since `{`, `}` and `$` are
// outside the name character class.
var imagePinRe = regexp.MustCompile(`(?m)^\s*image:\s*([A-Za-z0-9][A-Za-z0-9./_-]*):([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:#(.*))?$`)

// legacyPinMarker is the trailing-comment marker that exempts a pin from the
// one-tag-per-image rule below. It exists for exactly one case: the
// kratos-db-export service pins the *previous* Postgres major on purpose,
// because its binaries have to read a data directory written by that major
// (ADR-120). Without the marker, parseImagePins and templatePins would report
// the second Postgres tag as drift.
const legacyPinMarker = "vibewarden-legacy-pin"

// unmonitoredTemplateImages lists images pinned in the templates that have no
// counterpart in the dev compose file, together with the reason. Nothing bumps
// these automatically — Dependabot cannot parse .tmpl files (issue #1298) — so
// they need a manual audit. Keep the list as short as possible: adding an image
// here is a decision to maintain it by hand.
var unmonitoredTemplateImages = map[string]string{
	"otel/opentelemetry-collector-contrib": "OTLP pipeline ships only in the generated stack; the dev stack scrapes Prometheus and Loki directly",
	"jaegertracing/jaeger":                 "trace UI ships only in the generated stack; the dev stack has no tracing backend",
}

// imagePins maps an image name to the tag it is pinned to. Every pin of the
// same image inside one source must agree, so a single tag per name is enough.
type imagePins map[string]string

// pinScan holds the result of scanning one source (or the whole template tree)
// for image pins: the live pins, the pins carrying legacyPinMarker, and the file
// each one came from so failures can name it.
type pinScan struct {
	live         imagePins
	legacy       imagePins
	origin       map[string]string
	legacyOrigin map[string]string
}

func newPinScan() pinScan {
	return pinScan{
		live:         imagePins{},
		legacy:       imagePins{},
		origin:       map[string]string{},
		legacyOrigin: map[string]string{},
	}
}

// add records one regex match against source, routing it to the live or the
// legacy map, and reports an error when the same image is pinned to two
// different tags within the same bucket.
func (s pinScan) add(t *testing.T, source string, m []string) {
	t.Helper()

	name, tag, comment := m[1], m[2], m[3]
	pins, origin, kind := s.live, s.origin, ""
	if strings.Contains(comment, legacyPinMarker) {
		pins, origin, kind = s.legacy, s.legacyOrigin, " legacy"
	}
	if existing, ok := pins[name]; ok && existing != tag {
		t.Errorf("%s pins conflicting%s tags %q (%s) and %q for image %q — all services must share one tag",
			source, kind, existing, origin[name], tag, name)
		return
	}
	pins[name] = tag
	origin[name] = source
}

// parseImagePins extracts the image pins from content. It reports an error for
// every image pinned to two different tags within the same source, and fails
// the test if content pins no image at all — a zero-match regex would make the
// drift assertions vacuously true.
func parseImagePins(t *testing.T, source, content string) pinScan {
	t.Helper()

	matches := imagePinRe.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		t.Fatalf("%s: no image pin found — has the image reference syntax moved?", source)
	}

	scan := newPinScan()
	for _, m := range matches {
		scan.add(t, source, m)
	}
	return scan
}

// scanTemplates returns the image pins found across every embedded *.tmpl file.
func scanTemplates(t *testing.T) pinScan {
	t.Helper()

	scan := newPinScan()

	err := fs.WalkDir(templates.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".tmpl") {
			return nil
		}

		data, readErr := templates.FS.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, m := range imagePinRe.FindAllStringSubmatch(string(data), -1) {
			scan.add(t, path, m)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking embedded templates: %v", err)
	}

	if len(scan.live) == 0 {
		t.Fatal("no image pin found in any embedded template — has the image reference syntax moved?")
	}
	return scan
}

// templatePins returns the live image pins found across every embedded *.tmpl
// file, keyed by image name, together with the template each pin came from.
// Legacy pins are deliberately excluded: they track history, not upstream.
func templatePins(t *testing.T) (imagePins, map[string]string) {
	t.Helper()

	scan := scanTemplates(t)
	return scan.live, scan.origin
}

// devComposePins returns the live image pins of the repo-root
// docker-compose.yml.
func devComposePins(t *testing.T) imagePins {
	t.Helper()

	data, err := os.ReadFile(devComposePath)
	if err != nil {
		t.Fatalf("reading %s: %v", devComposePath, err)
	}
	return parseImagePins(t, devComposePath, string(data)).live
}

// sortedNames returns the image names of pins in a stable order so failures
// read the same way on every run.
func sortedNames(pins imagePins) []string {
	names := make([]string, 0, len(pins))
	for name := range pins {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// TestTemplateImagePins_MatchDevCompose verifies that every image pinned in a
// template uses the same tag as the dev compose file. Dependabot bumps the dev
// compose but cannot see .tmpl files (issue #1298), so this test is what makes
// a Dependabot PR fail until the templates are bumped with it. The two drifted
// apart before: the template stayed on OpenBao 2.2.0 while the dev stack moved
// to 2.5.2, so users exercised a version nobody tested (issue #1291).
func TestTemplateImagePins_MatchDevCompose(t *testing.T) {
	tmplPins, origin := templatePins(t)
	devPins := devComposePins(t)

	for _, name := range sortedNames(tmplPins) {
		devTag, monitored := devPins[name]
		if !monitored {
			continue // covered by TestTemplateImagePins_AreMonitoredOrDocumented
		}
		if tmplPins[name] != devTag {
			t.Errorf("image pin drift for %s: %s uses %q but %s uses %q — bump both together",
				name, devComposePath, devTag, origin[name], tmplPins[name])
		}
	}
}

// TestTemplateImagePins_AreMonitoredOrDocumented verifies that every image
// pinned in a template is either present in the Dependabot-parsed dev compose
// file or explicitly listed as unmonitored. Adding a new image to a template
// without one of the two fails here, so template-only pins cannot quietly
// accumulate (issue #1298).
func TestTemplateImagePins_AreMonitoredOrDocumented(t *testing.T) {
	tmplPins, origin := templatePins(t)
	devPins := devComposePins(t)

	for _, name := range sortedNames(tmplPins) {
		if _, monitored := devPins[name]; monitored {
			continue
		}
		if _, documented := unmonitoredTemplateImages[name]; !documented {
			t.Errorf("%s pins %s:%s, which is absent from %s and from unmonitoredTemplateImages — "+
				"add the image to the dev stack so Dependabot tracks it, or document why it is audited by hand",
				origin[name], name, tmplPins[name], devComposePath)
		}
	}
}

// TestUnmonitoredTemplateImages_HasNoStaleEntries verifies that the manual
// audit list stays honest: an entry must still be pinned by a template, and
// must still be missing from the dev compose file. Once an image reaches the
// dev stack, Dependabot covers it and the exemption has to go.
func TestUnmonitoredTemplateImages_HasNoStaleEntries(t *testing.T) {
	tmplPins, _ := templatePins(t)
	devPins := devComposePins(t)

	names := make([]string, 0, len(unmonitoredTemplateImages))
	for name := range unmonitoredTemplateImages {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		if _, pinned := tmplPins[name]; !pinned {
			t.Errorf("unmonitoredTemplateImages lists %q, but no template pins it — drop the entry", name)
		}
		if _, monitored := devPins[name]; monitored {
			t.Errorf("unmonitoredTemplateImages lists %q, but %s pins it too — Dependabot covers it, drop the entry",
				name, devComposePath)
		}
		if strings.TrimSpace(unmonitoredTemplateImages[name]) == "" {
			t.Errorf("unmonitoredTemplateImages entry %q has no reason — say why it is audited by hand", name)
		}
	}
}

// integrationImagePinRe captures the name and tag of a Go string literal whose
// entire contents are an image reference, e.g. `"postgres:17-alpine"` or
// `"oryd/kratos:v26.2.0"`. Requiring the literal to be exactly the reference is
// what keeps it free of false positives: `"postgres://user:pass@postgres:5432/db"`,
// `"VIBEWARDEN_RATE_LIMIT_REDIS_ADDRESS=redis:6379"` and `"image: redis:7-alpine"`
// all fail to match, because the name class excludes `/`, `=` and `:` after the
// tag, and the closing quote must follow the tag immediately.
var integrationImagePinRe = regexp.MustCompile(`"([A-Za-z0-9][A-Za-z0-9./_-]*):([A-Za-z0-9][A-Za-z0-9._-]*)"`)

// integrationTestPins walks internalRoot for *_integration_test.go files and
// returns every image reference they pin, keyed by image name, together with
// the file each pin came from. Only names that the dev compose file already
// tracks are returned — an unrelated `"foo:bar"` literal in some other test
// cannot trip the drift assertion.
func integrationTestPins(t *testing.T, tracked imagePins) (imagePins, map[string]string) {
	t.Helper()

	// Collect first, read second: reading inside the WalkDir callback trips
	// gosec G122 (symlink TOCTOU on a walked path).
	var files []string
	err := filepath.WalkDir(internalRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, "_integration_test.go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", internalRoot, err)
	}
	sort.Strings(files)

	pins := imagePins{}
	origin := map[string]string{}

	for _, path := range files {
		data, readErr := os.ReadFile(path) // #nosec G304 -- path comes from a WalkDir over a repo-local tree
		if readErr != nil {
			t.Fatalf("reading %s: %v", path, readErr)
		}
		for _, m := range integrationImagePinRe.FindAllStringSubmatch(string(data), -1) {
			name, tag := m[1], m[2]
			if _, ok := tracked[name]; !ok {
				continue
			}
			if existing, ok := pins[name]; ok && existing != tag {
				t.Errorf("integration tests pin conflicting tags %q (%s) and %q (%s) for image %q — all must share one tag",
					existing, origin[name], tag, path, name)
				continue
			}
			pins[name] = tag
			origin[name] = path
		}
	}
	return pins, origin
}

// TestIntegrationTestImagePins_MatchDevCompose verifies that every testcontainers
// image pinned in an integration test uses the same tag as the dev compose file.
//
// This is the third pin site, invisible to both Dependabot (which parses neither
// Go source nor .tmpl files) and to TestTemplateImagePins_MatchDevCompose. It is
// how a deliberate pin rots: someone bumps the testcontainers image and CI starts
// certifying a Postgres nobody runs, or the compose pin moves and the integration
// suite silently keeps exercising the old one. Two Postgres pins had already
// drifted to 16-alpine when this test was added (issue #1495, ADR-113).
func TestIntegrationTestImagePins_MatchDevCompose(t *testing.T) {
	devPins := devComposePins(t)
	testPins, origin := integrationTestPins(t, devPins)

	if len(testPins) == 0 {
		t.Fatalf("no image pin found in any *_integration_test.go under %s — has the testcontainers image syntax moved?", internalRoot)
	}

	for _, name := range sortedNames(testPins) {
		if testPins[name] != devPins[name] {
			t.Errorf("image pin drift for %s: %s uses %q but %s uses %q — bump both together",
				name, devComposePath, devPins[name], origin[name], testPins[name])
		}
	}
}

// previousPostgresMajor is the Postgres major the generated stack pinned before
// ADR-120 (ADR-113 §2 pinned 17), and therefore the only major the
// kratos-db-export service can read a data directory from. It is restated here
// so that moving the legacy pin is a deliberate act: an upgrade path that
// exports a major no released VibeWarden ever wrote is useless, and one that
// exports a major the exporter image cannot read is worse.
const previousPostgresMajor = 17

// postgresMajorRe captures the major out of a `<major>-alpine` Postgres tag.
var postgresMajorRe = regexp.MustCompile(`^(\d+)(?:\.\d+)*-alpine$`)

// exportScriptMajorRe captures EXPECTED_MAJOR out of the export script template.
var exportScriptMajorRe = regexp.MustCompile(`(?m)^EXPECTED_MAJOR=(\d+)\s*$`)

// postgresMajor parses the major out of a Postgres image tag.
func postgresMajor(t *testing.T, source, tag string) int {
	t.Helper()

	m := postgresMajorRe.FindStringSubmatch(tag)
	if m == nil {
		t.Fatalf("%s pins postgres:%s, whose major cannot be parsed — has the tag scheme changed?", source, tag)
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("%s: parsing Postgres major from %q: %v", source, tag, err)
	}
	return major
}

// TestPostgresLegacyExportPin_TrailsTheLivePin verifies the invariant the
// PostgreSQL upgrade path rests on: the kratos-db-export service runs the major
// that wrote the data it reads, which is strictly older than the major
// kratos-db now serves, and the export script agrees with it.
//
// This is the pin site no other test here can express, because it is the one
// place where two tags for one image name are correct rather than drift
// (ADR-120). Three things have to move together on the next major bump — the
// live pin, the legacy exporter pin, and EXPECTED_MAJOR inside
// postgres-export.sh.tmpl — and nothing except this test notices when one of
// them is left behind. An exporter whose binaries do not match the data
// directory cannot start the cluster at all, which would strand every stack
// coming from that release.
//
// The dev compose file is asserted to carry no legacy pin at all: it is the one
// file Dependabot parses, so a legacy pin there would be bumped automatically
// and silently defeat the exemption.
func TestPostgresLegacyExportPin_TrailsTheLivePin(t *testing.T) {
	scan := scanTemplates(t)
	devPins := devComposePins(t)

	liveTag, ok := devPins["postgres"]
	if !ok {
		t.Fatalf("%s pins no postgres image — has the dev stack dropped it?", devComposePath)
	}
	legacyTag, ok := scan.legacy["postgres"]
	if !ok {
		t.Fatalf("no template pins a postgres image marked %q — the kratos-db-export service must keep "+
			"the previous major, or a stack upgrading from it has no way to dump its data", legacyPinMarker)
	}

	live := postgresMajor(t, devComposePath, liveTag)
	legacy := postgresMajor(t, scan.legacyOrigin["postgres"], legacyTag)

	if legacy != previousPostgresMajor {
		t.Errorf("kratos-db-export pins postgres:%s, but the previous generated pin was major %d (%s). "+
			"The exporter's binaries must match the data directory it reads; if the supported upgrade "+
			"source really moved, update previousPostgresMajor and docs/upgrading.md with it.",
			legacyTag, previousPostgresMajor, scan.legacyOrigin["postgres"])
	}
	if legacy >= live {
		t.Errorf("kratos-db-export pins postgres:%s but kratos-db now serves postgres:%s — "+
			"the exporter must run an older major than the live server, or there is nothing to upgrade from",
			legacyTag, liveTag)
	}

	data, err := templates.FS.ReadFile("postgres-export.sh.tmpl")
	if err != nil {
		t.Fatalf("reading postgres-export.sh.tmpl: %v", err)
	}
	m := exportScriptMajorRe.FindSubmatch(data)
	if m == nil {
		t.Fatal("postgres-export.sh.tmpl sets no EXPECTED_MAJOR — the script's refusal to read a foreign " +
			"data directory is what keeps a wrong legacy pin from corrupting one")
	}
	scriptMajor, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatalf("parsing EXPECTED_MAJOR from postgres-export.sh.tmpl: %v", err)
	}
	if scriptMajor != legacy {
		t.Errorf("postgres-export.sh.tmpl expects major %d but kratos-db-export runs postgres:%s — "+
			"bump the pin and EXPECTED_MAJOR together", scriptMajor, legacyTag)
	}

	data, err = os.ReadFile(devComposePath)
	if err != nil {
		t.Fatalf("reading %s: %v", devComposePath, err)
	}
	if devScan := parseImagePins(t, devComposePath, string(data)); len(devScan.legacy) > 0 {
		t.Errorf("%s carries %d %s pin(s); Dependabot parses that file and would bump them, "+
			"so legacy pins belong in the templates only", devComposePath, len(devScan.legacy), legacyPinMarker)
	}
}

// javaMajorRe captures the Java major of a Temurin-based image tag in a
// Dockerfile `FROM` line. It matches both stages of the Spring Boot example:
// `maven:3.9-eclipse-temurin-25-alpine` (build) and `eclipse-temurin:25-jre-alpine`
// (runtime). The `eclipse-temurin[-:]` alternation is what distinguishes the
// Java major from the Maven major that precedes it in the build-stage tag.
var javaMajorRe = regexp.MustCompile(`(?m)^FROM\s+\S*eclipse-temurin[-:](\d+)`)

// TestSpringBootExample_BuildAndRuntimeShareJavaMajor verifies that the Spring
// Boot example's build stage and runtime stage run the same Java major.
//
// This is a fourth pin site with a constraint no tag-equality check can express:
// the two images have different names, so nothing above compares them, yet the
// pom sets no <java.version> and javac therefore targets whatever JDK the build
// stage ships. A newer build stage than runtime stage emits class files the
// runtime refuses with UnsupportedClassVersionError — an error that appears only
// when the container starts, long after the image builds green.
//
// Dependabot treats the two as independent and has proposed the split twice:
// runtime-only in #1494 (caught by hand in #1495, ADR-113) and build-only in
// #1499 (rejected in #1505). The maven image is now ignored in
// .github/dependabot.yml, which stops the automated half; this test stops the
// manual half.
func TestSpringBootExample_BuildAndRuntimeShareJavaMajor(t *testing.T) {
	data, err := os.ReadFile(springBootDockerfilePath)
	if err != nil {
		t.Fatalf("reading %s: %v", springBootDockerfilePath, err)
	}

	matches := javaMajorRe.FindAllStringSubmatch(string(data), -1)
	if len(matches) < 2 {
		t.Fatalf("%s: found %d Temurin FROM line(s), want the build and runtime stages — "+
			"has the example stopped using a multi-stage Temurin build?",
			springBootDockerfilePath, len(matches))
	}

	first := matches[0][1]
	for _, m := range matches[1:] {
		if m[1] != first {
			t.Errorf("%s: Java major drift between stages — one FROM uses Temurin %s, another uses %s. "+
				"The pom sets no <java.version>, so a newer build stage emits class files the runtime "+
				"rejects with UnsupportedClassVersionError. Bump every stage together.",
				springBootDockerfilePath, first, m[1])
		}
	}
}
