# Security policy

## Reporting a vulnerability

Please do not open a public issue for a security problem. Use GitHub's private vulnerability
reporting: open the repository's **Security** tab and choose **Report a vulnerability**
(a private security advisory). Include the version (`stackbridge version`), how you run it, and
steps to reproduce.

You can expect an acknowledgement within a few days. Fixes are released as a new version and
described in the advisory and in `CHANGELOG.md`.

## Supported versions

Only the latest release receives security fixes.

| Version | Supported |
|---|---|
| latest release (0.2.x) | yes |
| v0.1.0-hackathon | no |

## Security model

StackBridge is a single-user, self-hosted app. It has no accounts and no per-user separation, so
anyone who can sign in has full access to all profiles.

- **Listening:** the default address is `127.0.0.1:8080`. Listening on any other address without
  `STACKBRIDGE_PASSWORD` is refused at startup unless `STACKBRIDGE_ALLOW_NO_AUTH=1`.
- **Password:** `STACKBRIDGE_PASSWORD` enables a login. Sessions are HMAC-signed, `HttpOnly`,
  `SameSite=Lax` cookies valid for 30 days (`Secure` with `STACKBRIDGE_COOKIE_SECURE=1`). The
  JSON API also accepts HTTP Basic auth. Failed logins are rate limited per client address;
  behind a reverse proxy add rate limiting at the proxy.
- **Web hardening:** cross-origin state-changing requests are rejected (CSRF protection), a strict
  Content-Security-Policy forbids inline scripts and styles, and other security headers are set.
  Request bodies are size-limited. AI-generated resource links are rendered only for `https`.
- **Secrets:** API keys are read from the environment only. They are never logged, rendered on a
  page, stored in the database or included in error messages.
- **LLM output** is untrusted: it is validated against a strict schema and domain rules before it
  is used, and falls back to deterministic rules when invalid.
- **CLI providers:** the `claude` and `codex` providers run the locally installed CLIs with your
  logged-in account; the `codex` provider runs in a read-only sandbox that can still read local
  files.
- **Out of scope:** attacks that need an authenticated user to act against their own data, and
  exposing the app to the internet without TLS and a reverse proxy.
