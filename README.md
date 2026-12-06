# Appanel

A self-hosted hosting control panel for Ubuntu and Debian servers, in the spirit of cPanel, aaPanel and FlyPanel. One Go binary, no database server, no runtime to install.

> **Status: early development (Phase 1).** The foundation works and is tested; most hosting features are still ahead. See the [roadmap](#roadmap). Don't run this on a production server yet.

## What works today

| Area | State |
| --- | --- |
| Single binary (`appanel`), dashboard embedded | done |
| One-line installer (`install.sh`): checksum-verified download, systemd service, opens ufw port, uninstall | done |
| Random port + secret URL path (everything else returns 404) | done |
| Self-signed HTTPS by default | done |
| Login: PBKDF2-SHA256 passwords, login throttling, CSRF header, strict cookies | done |
| Optional 2FA (TOTP, works with any authenticator app) | done |
| Dashboard: control-room hero, live CPU, memory, network sparklines and disk gauge, health checklist, quick actions | done |
| File Manager: browse, edit, upload, download, rename, delete, new folder | done |
| Web terminal: real root shell over WebSocket, colours, history, tab completion, Ctrl+C, resize | done |
| Release pipeline: every push to `main` publishes binaries the installer downloads | done |
| Websites: static, PHP and reverse-proxy (Node/Python/Docker) sites on Nginx; enable/disable/remove; `nginx -t` before every reload with automatic rollback | done |
| Cron jobs: schedule presets, validation, pause/resume, run now with output; written to `/etc/cron.d/appanel` | done |
| Firewall (ufw): install, on/off, add/delete rules, quick presets; SSH and the panel port can never be closed by mistake | done |
| Databases: install MariaDB/MySQL or PostgreSQL, create a database + user with a generated password (shown once), reset password, delete | done |
| Backups: site files (tar.gz) and database dumps, download, restore, delete; one-click nightly backups keeping the newest 7 (`appanel backup-all`) | done |
| DNS: connect Cloudflare, DigitalOcean or Vultr with an API token, list domains, add/edit/delete records, one-click "point this name to my server" | done |
| Wildcard SSL: one certificate for `domain` and `*.domain` via Cloudflare DNS-01; subdomain sites can reuse it with one click | done |
| Panel domain: open the panel at `https://your-domain/secret-path/` with a real certificate; once attached the server's IP address no longer opens the panel (CLI: `appanel domain set`, or Settings) | done |
| Custom login URL: choose your own secret path or generate one (CLI: `appanel path set`, or Settings) | done |
| Updates: see the latest release, one-click update from Settings (checksum-verified, test-run before it replaces the binary), `appanel update`, or re-run the installer | done |
| One-click WordPress: new site + database + user, checksum-verified download, wp-config with fresh salts, automatic setup (WP-CLI), optional HTTPS; rolls back if anything fails | done |
| WordPress manager: change any user's password (or generate one), install, update, activate and delete plugins and themes from WordPress.org, site settings, permalinks, maintenance mode, core updates, cache flush | done |
| App deploy and process manager: run Node.js and Python apps as systemd services (own unprivileged user, restart on crash) or Docker containers; Git deploy, env variables, live logs, start/stop/redeploy, publish on a domain through Nginx | done |
| One-click apps and automatic runtimes: Node.js 22, Git, Python and Docker are installed when an app needs them; installs run as background jobs (no proxy timeouts); the Nexishare preset also creates the MySQL database, the secret key and all settings | done |
| Activity tab: every install and deploy (Node.js, MySQL, PHP/WordPress, apps) streams its commands and downloads live, with running/done/failed history | done |
| Alerts: Telegram and email notices for high CPU/memory/disk, expiring SSL, failing apps and failed backups, with a reminder interval and "back to normal" messages; test buttons for each channel | done |
| Public REST API with API keys (full or read-only, shown once, stored as hashes; keys cannot touch passwords, 2FA, keys, alert settings, updates or the terminal) and a remote CLI: `appanel connect`, `status`, `sites`, `apps restart NAME`, `api /path` | done |
| Team: extra accounts with roles (admin, editor, viewer) enforced on every request, including API keys; last admin and self-delete protected, password reset signs the person out | done |
| MCP server for AI assistants (Claude, Cursor, …) at `https://your-domain/<secret>/mcp`: sign in with OAuth (PKCE, dynamic client registration, approve on the panel) or an API key; 40+ tools (sites, SSL, backups, databases + SQL, one-click apps and GitHub deploy, firewall, cron, DNS, files); works on an attached domain or behind a tunnel, always over HTTPS; tools run with the caller's own role. Each person can disconnect connected apps any time from Account | done |
| AI assistant: chat about errors, app logs, failed installs and server status with Anthropic, OpenAI or any OpenAI-compatible provider (OpenRouter, Ollama, ...); attachments are redacted of passwords and tokens first; "Ask the assistant why" on failed activity | done |
| Database browser: tables, paged rows and a one-statement SQL console for MariaDB/MySQL and PostgreSQL databases (system databases are off limits) | done |
| Two-factor sign-in (TOTP) with a QR code to scan, or a setup key | done |
| Redesigned interface: top bar with search, status and theme, grouped sidebar, dialogs and toasts, Ctrl+K quick jump, redesigned sign-in, light and dark themes, mobile layout | done |
| Free SSL: Let's Encrypt via Certbot (HTTP-01), expiry shown in the panel, "Force HTTPS", auto-renewal | done |
| One-click "Install Nginx & Certbot" (and optionally PHP-FPM) from the panel | done |
| Full-screen terminal programs (vim, nano, htop, less, top) | done |
| Everything else in the roadmap | planned |

## Hosting a website

1. **Settings → Let's Encrypt:** enter a contact email once.
2. **Websites:** if Nginx and Certbot are missing, click *Install Nginx & Certbot*.
3. **Add a website:** domain, optional extra names, and a type (static, PHP, or reverse proxy to an app on `http://127.0.0.1:PORT`). Files go in `/var/www/<domain>/public_html`; the *Files* button opens that folder.
4. Point the domain's DNS A/AAAA record at the server, then click **Get SSL**. Afterwards you can switch on **Force HTTPS**. Certbot's timer renews certificates automatically and reloads Nginx.

Removing a website only removes its Nginx config; its files and certificate stay on the server.

## Install

On a fresh Ubuntu or Debian server, as root:

```sh
curl -fsSL https://raw.githubusercontent.com/usmanawa2153-beep/appanel/main/install.sh | sudo bash
```

The installer picks a random port and secret URL, creates the `admin` account with a random password and prints all three once. Open the URL, accept the self-signed certificate warning, sign in, then change the password and enable 2FA under **Settings**.

Useful commands:

```sh
appanel info              # show the access URL again
appanel reset-password    # print a new random admin password
appanel disable-2fa       # lock-out recovery
systemctl status appanel
```

Installer options (environment variables): `APPANEL_VERSION`, `APPANEL_PORT`, `APPANEL_HOST`, `APPANEL_NO_TLS=1`. Running the installer again upgrades the binary and keeps your login and settings.

Uninstall (keeps your data) or remove everything:

```sh
curl -fsSL https://raw.githubusercontent.com/usmanawa2153-beep/appanel/main/install.sh | sudo bash -s -- --uninstall
curl -fsSL https://raw.githubusercontent.com/usmanawa2153-beep/appanel/main/install.sh | sudo bash -s -- --uninstall --purge
```

Releases are built by GitHub Actions on every push to `main` (version `v0.1.<run number>`), or from a `v*` tag.

## Build from source

Needs Go 1.24 or newer.

```sh
make build         # -> bin/appanel
make test
APPANEL_DATA=./data ./bin/appanel init --listen 127.0.0.1
APPANEL_DATA=./data ./bin/appanel serve
```

## Security model

- The panel only answers under its secret path; scanners hitting the port see a plain 404.
- Passwords are hashed with PBKDF2-HMAC-SHA256 (600k iterations). Five failed attempts lock an IP for 15 minutes; the check uses the socket address, never `X-Forwarded-For`.
- Sessions are HttpOnly, SameSite=Strict, `Secure` over TLS, and live in memory (a restart signs everyone out). Changing the password signs out other devices.
- State-changing requests need a custom CSRF header that browsers cannot send cross-site.
- The UI builds all DOM with `textContent` and ships a strict Content-Security-Policy (no inline script or style).
- The File Manager confines every path to its root, resolves symlinks before checking, writes atomically and never follows a symlink out of the root.
- Everything written into an Nginx config (domains, aliases, proxy address, document root, PHP socket) is checked against a strict allowlist first, so a hostile value cannot inject directives. Configs are validated with `nginx -t` and rolled back if rejected.
- The firewall always allows SSH and the panel port before turning on, and refuses to delete the rule that keeps them open. Deletes are checked against what the UI showed, so a stale list cannot remove the wrong rule.
- Backups live in `/var/backups/appanel` (mode 0700, files 0600). File names are validated against an exact pattern and symlinks are never followed, so a download or delete can never reach outside that folder. A failed or empty backup is discarded instead of kept.
- The Cloudflare token is checked with Cloudflare before it is saved, is stored only in the panel's private data file, is sent only in an Authorization header, and is never returned by any API call. "Point to server" refuses to overwrite a CNAME so mail and other records are not broken silently.
- For wildcard certificates the Cloudflare token is also written to `/etc/appanel/cloudflare.ini` (folder 0700, file 0600) because certbot needs it for automatic renewals. If you change the token, request the wildcard certificate again so renewals use the new one.
- With a panel domain the panel listens on 127.0.0.1 only and answers requests for that exact host name; anything else (the IP address, another name) gets a blank 404, and Nginx is the only way in. The login limiter then uses the real client address that Nginx sets in `X-Real-IP`, trusted only from the loopback socket. The panel's own Nginx site cannot be disabled or removed from the Websites page. Changing the domain or login URL asks for your password again and applies the new settings only after the domain's certificate was obtained, so a failure cannot lock you out.
- Updates download only from this project's GitHub releases, are verified against the published SHA-256, started once as a test, and only then replace the installed binary (the old one is kept as `appanel.prev`). Applying an update asks for your password.
- WordPress downloads are verified against wordpress.org's published SHA-1, the archive is unpacked with strict path checks (no symlinks, nothing outside the site folder), `wp-config.php` is mode 0640 with random salts and a random table prefix, and a failed install removes the site, files and database it created. The admin password is generated, shown once and never stored; it is passed to WP-CLI on its command line for a few seconds.
- Cron commands run as root; they are single-line only and `%` is escaped so a command cannot be split.
- The terminal WebSocket needs a valid session and a same-origin `Origin` header (blocks cross-site hijacking), and is capped at 5 open terminals.
- The panel runs as root because it has to manage the server. Treat access to it like root SSH access: keep 2FA on and the port firewalled where you can.

Found a vulnerability? Please open a private security advisory on GitHub rather than a public issue.

## Roadmap

1. **Phase 1:** installer, Go agent, auth, dashboard, File Manager, web terminal *(done, apart from full-screen terminal apps)*
2. **Phase 2:** websites on Nginx, Let's Encrypt SSL *(done)*; Cloudflare DNS and wildcard certificates *(done)*; DigitalOcean and Vultr DNS *(done; Namecheap, GoDaddy and Route 53 later)*
3. **Phase 3:** MySQL/Postgres and a database manager, cron, firewall, backups
4. **Phase 4:** Node/Python/Docker app deploy, process manager, one-click apps
5. **Phase 5:** Telegram/email alerts, AI assistant, REST API + CLI, multi-user accounts

The user model already stores a role per account so multi-user can be added without a data migration. The dashboard is currently dependency-free JavaScript; a React + Vite front end is planned once the API settles.

## Layout

```
cmd/appanel/        CLI entrypoint: init, serve, reset-password, ...
internal/auth/      passwords, TOTP, sessions, rate limiting
internal/config/    config file, random port and secret path
internal/files/     path-confined file operations
internal/server/    HTTP API and security headers
internal/sites/     websites: validation, Nginx vhosts, Let's Encrypt
internal/backups/   site and database backups
internal/dns/       Cloudflare API client
internal/updater/   release check and self-update
internal/apps/      one-click apps (WordPress)
internal/deploy/    Node/Python/Docker app deploy and process manager
internal/alerts/    Telegram and email alerts (rules, sender, watcher)
internal/ai/        language-model client (Anthropic, OpenAI, custom) and secret redaction
internal/qr/        QR code encoder for 2FA setup
internal/cron/      cron jobs rendered into /etc/cron.d
internal/databases/ MariaDB/MySQL and PostgreSQL management
internal/firewall/  ufw driver with lock-out protection
internal/execx/     command runner interface (fakeable in tests)
internal/store/     persistence (JSON file today, swappable)
internal/system/    /proc metrics
internal/term/      PTY shell sessions
internal/ws/        WebSocket (RFC 6455) server
internal/tlsutil/   self-signed certificate
web/ui/             embedded dashboard
install.sh          installer for Ubuntu/Debian
```

## License

Appanel is open source under the [Apache License 2.0](LICENSE). You can use, modify, share and sell it, including offering it as a hosted service, as long as you keep the license and the [NOTICE](NOTICE) in place and mark files you changed. It comes with a patent grant and no warranty.

