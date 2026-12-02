// Behavioural tests for the built-in auth UI page scripts (#1527).
//
// Each test runs the real inline script from the template against a fake Kratos
// that reproduces the two production behaviours the pages used to ignore:
// an expired flow answers 410, and creating a flow rotates the anti-CSRF token.
//
// Run via `make check` (target: check-authui-js).

import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { loadPage, fakeKratos, jsonResponse } from './harness.mjs';

const templates = path.resolve(fileURLToPath(new URL('.', import.meta.url)), '../../templates');
const loginHTML = path.join(templates, 'login.html');
const registrationHTML = path.join(templates, 'registration.html');
const settingsHTML = path.join(templates, 'settings.html');

const credentials = { byName: { identifier: 'user@example.com', password: 'correct horse' } };

function oidcNode(provider) {
  return {
    group: 'oidc',
    attributes: { name: 'provider', type: 'submit', value: provider },
    meta: { label: { text: provider } },
  };
}

function errorText(page) {
  const box = page.el('error-box');
  return box.style.display === 'block' ? box.textContent : '';
}

// ---------------------------------------------------------------------------
// Flow initialisation transport
//
// A browser answers fetch(..., { redirect: 'manual' }) with an opaque-redirect
// response: status 0, empty header list, null body. Page code that reads the
// Location header off one of those can never start a flow, so both the fake and
// the pages are pinned here.
// ---------------------------------------------------------------------------

test('harness: redirect "manual" yields the browser opaque-redirect shape', async () => {
  const kratos = fakeKratos('login');
  const res = await kratos.fetch('https://app.test/self-service/login/browser', { redirect: 'manual' });

  assert.equal(res.status, 0);
  assert.equal(res.type, 'opaqueredirect');
  assert.equal(res.ok, false);
  assert.equal(res.url, '', 'the final URL is hidden from an opaque redirect');
  assert.equal(res.headers.get('location'), null, 'no header is readable');
  assert.equal(res.headers.get('Location'), null);
  await assert.rejects(() => res.json(), 'an opaque redirect has no body');
});

const initPages = [
  { name: 'login', html: loginHTML, kind: 'login', csrfID: 'csrf-token' },
  { name: 'registration', html: registrationHTML, kind: 'registration', csrfID: 'csrf-token' },
  { name: 'settings', html: settingsHTML, kind: 'settings', csrfID: 'password-csrf-token' },
];

for (const page of initPages) {
  test(page.name + ': starts a fresh flow without reading an opaque redirect', async () => {
    const kratos = fakeKratos(page.kind);
    const guarded = async (url, opts = {}) => {
      assert.notEqual(
        opts.redirect,
        'manual',
        'redirect "manual" returns an unreadable opaque response in a browser',
      );
      return kratos.fetch(url, opts);
    };

    const loaded = await loadPage(page.html, {
      url: 'https://app.test/_vibewarden/' + page.kind + '?flow=long-gone',
      fetch: guarded,
    });

    assert.equal(kratos.inits, 1, 'a fresh browser flow must be initialised');
    assert.equal(loaded.el(page.csrfID).value, 'csrf-1', 'the page is bound to the fresh flow');
    assert.equal(errorText(loaded), '');
  });
}

// ---------------------------------------------------------------------------
// Login
// ---------------------------------------------------------------------------

test('login: page load with an expired ?flow= starts a fresh flow instead of erroring', async () => {
  const kratos = fakeKratos('login');
  const page = await loadPage(loginHTML, {
    url: 'https://app.test/_vibewarden/login?flow=long-gone',
    fetch: kratos.fetch,
  });

  assert.equal(kratos.inits, 1, 'a fresh browser flow must be initialised');
  assert.equal(page.el('flow-id').value, 'flow-1');
  assert.equal(page.el('csrf-token').value, 'csrf-1');
  assert.equal(errorText(page), '');
});

test('login: flow expired while the page sat open — submit self-recovers', async () => {
  const kratos = fakeKratos('login');
  const page = await loadPage(loginHTML, { url: 'https://app.test/_vibewarden/login', fetch: kratos.fetch });
  assert.equal(page.el('csrf-token').value, 'csrf-1');

  // The lifespan elapses while the page is idle.
  kratos.expireAll();

  await page.submit('login-form', credentials);

  assert.equal(kratos.posts.length, 1, 'exactly one submit');
  assert.equal(kratos.posts[0].body.csrf_token, 'csrf-2', 'posts the re-initialised flow token, not the page-load one');
  assert.equal(kratos.posts[0].body.identifier, 'user@example.com', 'keeps the typed identifier');
  assert.deepEqual(page.navigations, ['/'], 'login succeeds and navigates to return_to');
  assert.equal(errorText(page), '', 'the user is never asked to refresh');
});

test('login: flow dies between the pre-submit fetch and the POST — retries once', async () => {
  const kratos = fakeKratos('login');
  let armed = false; // armed only after the page has loaded its first flow
  const racyFetch = async (url, opts) => {
    const res = await kratos.fetch(url, opts);
    if (armed && url.includes('/login/flows?id=')) {
      armed = false;
      kratos.expireAll(); // expires after the page read it, before it posts
    }
    return res;
  };

  const page = await loadPage(loginHTML, { url: 'https://app.test/_vibewarden/login', fetch: racyFetch });
  armed = true;
  await page.submit('login-form', credentials);

  assert.equal(kratos.posts.length, 2, 'one rejected POST, one retry');
  assert.equal(kratos.posts[0].body.csrf_token, 'csrf-1');
  assert.equal(kratos.posts[1].body.csrf_token, 'csrf-2');
  assert.deepEqual(page.navigations, ['/']);
  assert.equal(errorText(page), '');
});

test('login: security_csrf_violation is recovered, not rendered as dead state', async () => {
  const kratos = fakeKratos('login');
  const page = await loadPage(loginHTML, { url: 'https://app.test/_vibewarden/login', fetch: kratos.fetch });

  // Another flow rotates the anti-CSRF cookie; flow-1 is still alive but its
  // token is now rejected. This is the failure reported in #1527.
  kratos.newFlow();

  await page.submit('login-form', credentials);

  assert.equal(kratos.posts.length, 2, 'rejected POST plus one retry');
  assert.equal(kratos.posts[1].body.csrf_token, 'csrf-3', 'retry uses a freshly minted token');
  assert.deepEqual(page.navigations, ['/']);
  assert.notEqual(page.el('flow-id').value, '', 'an error envelope must never blank the flow id');
  assert.equal(errorText(page), '');
});

test('login: a real credential error is shown once and is not retried', async () => {
  const kratos = fakeKratos('login');
  kratos.success = (flowID) => {
    const flow = kratos.flows.get(flowID);
    flow.ui.messages = [{ id: 4000006, type: 'error', text: 'The provided credentials are invalid.' }];
    return jsonResponse(400, flow);
  };

  const page = await loadPage(loginHTML, { url: 'https://app.test/_vibewarden/login', fetch: kratos.fetch });
  await page.submit('login-form', credentials);

  assert.equal(kratos.posts.length, 1, 'a validation error must not trigger a flow retry');
  assert.match(errorText(page), /credentials are invalid/);
  assert.equal(page.navigations.length, 0);
});

test('login: re-rendering a flow does not duplicate the social buttons', async () => {
  const kratos = fakeKratos('login');
  kratos.newFlow = ((orig) => () => {
    const flow = orig();
    flow.ui.nodes.push(oidcNode('github'));
    return flow;
  })(kratos.newFlow);
  kratos.success = (flowID) => jsonResponse(400, kratos.flows.get(flowID));

  const page = await loadPage(loginHTML, { url: 'https://app.test/_vibewarden/login', fetch: kratos.fetch });
  assert.equal(page.el('social-buttons').children.length, 1);

  await page.submit('login-form', credentials);
  assert.equal(page.el('social-buttons').children.length, 1, 'applyFlow replaces the buttons rather than appending');
});

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

const registrationInput = {
  byName: { 'traits.email': 'new@example.com' },
  byID: { password: 'correct horse', 'password-confirm': 'correct horse' },
};

test('registration: expired flow on submit self-recovers with a fresh token', async () => {
  const kratos = fakeKratos('registration');
  const page = await loadPage(registrationHTML, {
    url: 'https://app.test/_vibewarden/registration',
    fetch: kratos.fetch,
  });

  kratos.expireAll();
  await page.submit('reg-form', registrationInput);

  assert.equal(kratos.posts.length, 1);
  assert.equal(kratos.posts[0].body.csrf_token, 'csrf-2');
  assert.equal(kratos.posts[0].body['traits.email'], 'new@example.com', 'keeps the typed email');
  assert.deepEqual(page.navigations, ['/']);
  assert.equal(errorText(page), '');
});

test('registration: security_csrf_violation is retried once', async () => {
  const kratos = fakeKratos('registration');
  const page = await loadPage(registrationHTML, {
    url: 'https://app.test/_vibewarden/registration',
    fetch: kratos.fetch,
  });

  kratos.newFlow();
  await page.submit('reg-form', registrationInput);

  assert.equal(kratos.posts.length, 2);
  assert.equal(kratos.posts[1].body.csrf_token, 'csrf-3');
  assert.deepEqual(page.navigations, ['/']);
  assert.notEqual(page.el('flow-id').value, '');
});

test('registration: a field-level error is rendered and not retried', async () => {
  const kratos = fakeKratos('registration');
  kratos.success = (flowID) => {
    const flow = kratos.flows.get(flowID);
    flow.ui.messages = [{ type: 'error', text: 'That email address is already taken.' }];
    return jsonResponse(400, flow);
  };

  const page = await loadPage(registrationHTML, {
    url: 'https://app.test/_vibewarden/registration',
    fetch: kratos.fetch,
  });
  await page.submit('reg-form', registrationInput);

  assert.equal(kratos.posts.length, 1);
  assert.match(errorText(page), /already taken/);
});

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

const passwordChange = { byID: { 'new-password': 'a new secret', 'confirm-password': 'a new secret' } };

test('settings: expired flow on password change self-recovers', async () => {
  const kratos = fakeKratos('settings');
  const page = await loadPage(settingsHTML, { url: 'https://app.test/_vibewarden/settings', fetch: kratos.fetch });
  assert.equal(page.el('password-csrf-token').value, 'csrf-1');

  kratos.expireAll();
  await page.submit('password-form', passwordChange);

  assert.equal(kratos.posts.length, 1);
  assert.equal(kratos.posts[0].body.csrf_token, 'csrf-2');
  assert.equal(kratos.posts[0].body.password, 'a new secret');
  assert.equal(page.el('success-box').style.display, 'block');
  assert.equal(errorText(page), '');
});

test('settings: security_csrf_violation on password change is retried once', async () => {
  const kratos = fakeKratos('settings');
  const page = await loadPage(settingsHTML, { url: 'https://app.test/_vibewarden/settings', fetch: kratos.fetch });

  kratos.newFlow();
  await page.submit('password-form', passwordChange);

  assert.equal(kratos.posts.length, 2);
  assert.equal(kratos.posts[1].body.csrf_token, 'csrf-3');
  assert.equal(page.el('success-box').style.display, 'block');
});

test('settings: a policy error is rendered and not retried', async () => {
  const kratos = fakeKratos('settings');
  kratos.success = (flowID) => {
    const flow = kratos.flows.get(flowID);
    flow.ui.messages = [{ type: 'error', text: 'The password can not be used because it is too similar to the email.' }];
    return jsonResponse(400, flow);
  };

  const page = await loadPage(settingsHTML, { url: 'https://app.test/_vibewarden/settings', fetch: kratos.fetch });
  await page.submit('password-form', passwordChange);

  assert.equal(kratos.posts.length, 1);
  assert.match(errorText(page), /too similar/);
});

// ---------------------------------------------------------------------------
// Already-logged-in sessions (#1549)
//
// Kratos refuses to mint a login or registration flow for a browser that
// already holds a session: 400 session_already_available, a body with no `ui`
// section and no ?flow= redirect. The pages used to treat that as a failed
// init and show "Could not start login session. Please try again." — an error
// no amount of retrying could clear, for a user who was in fact logged in.
// ---------------------------------------------------------------------------

const sessionPages = [
  {
    name: 'login',
    html: loginHTML,
    kind: 'login',
    form: 'login-form',
    input: credentials,
    initError: /Could not start login session/,
  },
  {
    name: 'registration',
    html: registrationHTML,
    kind: 'registration',
    form: 'reg-form',
    input: registrationInput,
    initError: /Could not start registration session/,
  },
];

for (const page of sessionPages) {
  test(page.name + ': an existing session continues to return_to instead of erroring', async () => {
    const kratos = fakeKratos(page.kind);
    kratos.sessionActive = true;

    const loaded = await loadPage(page.html, {
      url: 'https://app.test/_vibewarden/' + page.kind,
      fetch: kratos.fetch,
    });

    assert.deepEqual(loaded.navigations, ['/'], 'the user is sent on, not shown an error');
    assert.equal(errorText(loaded), '', 'session_already_available is not a failure');
    assert.equal(kratos.inits, 1, 'no retry storm against the init endpoint');
  });

  test(page.name + ': an existing session honours an explicit return_to', async () => {
    const kratos = fakeKratos(page.kind);
    kratos.sessionActive = true;

    const loaded = await loadPage(page.html, {
      url: 'https://app.test/_vibewarden/' + page.kind + '?return_to=%2Fdashboard',
      fetch: kratos.fetch,
    });

    assert.deepEqual(loaded.navigations, ['/dashboard']);
    assert.equal(errorText(loaded), '');
  });

  test(page.name + ': an existing session never follows an off-origin return_to', async () => {
    const kratos = fakeKratos(page.kind);
    kratos.sessionActive = true;

    const loaded = await loadPage(page.html, {
      url: 'https://app.test/_vibewarden/' + page.kind + '?return_to=https%3A%2F%2Fevil.test%2Fx',
      fetch: kratos.fetch,
    });

    assert.deepEqual(loaded.navigations, ['/'], 'an unsafe return_to falls back to "/"');
  });

  test(page.name + ': a session appearing mid-page makes the submit continue, not fail', async () => {
    const kratos = fakeKratos(page.kind);
    const loaded = await loadPage(page.html, {
      url: 'https://app.test/_vibewarden/' + page.kind,
      fetch: kratos.fetch,
    });
    assert.equal(errorText(loaded), '');

    // The user signs in through another tab while this page sits open.
    kratos.sessionActive = true;
    await loaded.submit(page.form, page.input);

    assert.equal(kratos.posts.length, 1, 'session_already_available is not a stale flow to retry');
    assert.deepEqual(loaded.navigations, ['/']);
    assert.equal(errorText(loaded), '');
  });

  test(page.name + ': a genuine init failure still shows the banner', async () => {
    const kratos = fakeKratos(page.kind);
    const brokenFetch = async (url, opts) => {
      if (url.includes('/' + page.kind + '/browser')) {
        return jsonResponse(500, { error: { id: 'internal_server_error', message: 'boom' } });
      }
      return kratos.fetch(url, opts);
    };

    const loaded = await loadPage(page.html, {
      url: 'https://app.test/_vibewarden/' + page.kind,
      fetch: brokenFetch,
    });

    assert.match(errorText(loaded), page.initError);
    assert.equal(loaded.navigations.length, 0, 'a broken init must not navigate anywhere');
  });
}
