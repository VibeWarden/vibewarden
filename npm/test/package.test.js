'use strict';

const test = require('node:test');
const assert = require('node:assert');

const pkg = require('../package.json');

// npm's registry validates a provenance bundle by comparing package.json's
// repository.url against the repository recorded by the GitHub OIDC claim,
// and that comparison is case-sensitive. The org's canonical casing is
// "VibeWarden"; publishing with "vibewarden" fails with E422:
//
//   Error verifying sigstore provenance bundle: Failed to validate repository
//   information: package.json: "repository.url" is
//   "git+https://github.com/vibewarden/vibewarden.git", expected to match
//   "https://github.com/VibeWarden/vibewarden" from provenance
//
// See #1661. Pinned exactly so a future edit cannot quietly lowercase it again.
const EXPECTED_REPOSITORY_URL = 'git+https://github.com/VibeWarden/vibewarden.git';
const PROVENANCE_REPOSITORY = 'https://github.com/VibeWarden/vibewarden';

test('repository.url matches the provenance repository casing exactly', () => {
  assert.strictEqual(pkg.repository.url, EXPECTED_REPOSITORY_URL);
});

test('repository.url normalises to the provenance repository URL', () => {
  const normalised = pkg.repository.url.replace(/^git\+/, '').replace(/\.git$/, '');
  assert.strictEqual(normalised, PROVENANCE_REPOSITORY);
});

test('package identity stays on the published name and subdirectory', () => {
  assert.strictEqual(pkg.name, '@vibewarden/cli');
  assert.strictEqual(pkg.repository.type, 'git');
  assert.strictEqual(pkg.repository.directory, 'npm');
});
