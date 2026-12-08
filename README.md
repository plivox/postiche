# Postiche

[![CI](https://github.com/plivox/postiche/actions/workflows/ci.yml/badge.svg)](https://github.com/plivox/postiche/actions/workflows/ci.yml)

Fake mail servers for development. Point your application at Postiche instead of a real mail server: it accepts every message, whatever the sender, recipients or credentials, keeps it in a SQLite database instead of delivering it, and lets you read it back.

- **SMTP** server that queues every message.
- **IMAP** server, minimal, to read the messages with a mail client.
- **HTTP API** and **CLI** to look at the SMTP queue, create accounts, read mailboxes and fetch new mail.

> Formerly **FakeSMTPd**.

## Installation

**Homebrew** (macOS and Linux):

```sh
brew install plivox/tap/postiche
```

**Install script** (macOS and Linux, see [`install.sh`](install.sh)):

```sh
curl -fsSL https://raw.githubusercontent.com/plivox/postiche/main/install.sh | sh
```

**Windows**: download `postiche_windows_amd64.zip` from the [releases](https://github.com/plivox/postiche/releases/latest) and put `postiche.exe` in your `PATH`.

**With Go** (1.27+):

```sh
go install github.com/plivox/postiche/cmd/postiche@latest
```

> On macOS, a binary downloaded with a browser is blocked by Gatekeeper because it isn't signed. Run `xattr -d com.apple.quarantine postiche` once, or use the install script above.

### Docker

A small [distroless](https://github.com/GoogleContainerTools/distroless) image (no shell, about 7 MB compressed) is published for `linux/amd64` and `linux/arm64`, tagged with the version (`0.3.0`), the minor version (`0.3`) and `latest`:

```sh
docker run --rm -p 2525:2525 -p 1143:1143 -p 8025:8025 ghcr.io/plivox/postiche
docker exec <container> postiche account add '*@example.com' -p secret
```

In the image, the servers listen on every interface and the database is `/home/nonroot/postiche.db`: mount a volume on `/home/nonroot` to keep it. The image runs as `nonroot` (uid 65532).

To add Postiche to another image, copy the binary from it:

```dockerfile
COPY --from=ghcr.io/plivox/postiche:0.3 /usr/local/bin/postiche /usr/local/bin/postiche
```

With Docker Compose, next to the application under test:

```yaml
services:
  mail:
    image: ghcr.io/plivox/postiche:0.3
    environment:
      POSTICHE_ACCOUNTS: "*:secret"  # one mailbox for every address
    ports: ["1143:1143", "8025:8025"]  # SMTP is reached on mail:2525
```

## Usage

```sh
postiche serve                     # SMTP :2525, IMAP :1143, API :8025, on 127.0.0.1
postiche serve --store :memory:    # keep nothing on disk
```

Then, in another terminal:

```sh
postiche account add '*@example.com'      # catch every address of example.com
# ... your application sends an email to bob@example.com ...
postiche mail fetch '*@example.com'       # print the new mail
```

| Server | Default address  | Authentication                                 |
| ------ | ---------------- | ---------------------------------------------- |
| SMTP   | `127.0.0.1:2525` | None, or any `AUTH PLAIN` credentials          |
| IMAP   | `127.0.0.1:1143` | The account's address and password             |
| API    | `127.0.0.1:8025` | None, or `Authorization: Bearer <api.token>`   |

None of them requires TLS. Set a certificate and a key in the configuration to offer STARTTLS on SMTP and IMAP.

### How messages are delivered

Every message received over SMTP goes to the **queue**, with one line per recipient. Each recipient gets the message in the `INBOX` of:

1. the **account** with its address, if there is one;
2. else the **catch-all** of its domain, `*@example.com`;
3. else the global catch-all, `*`.

A catch-all gets a message once, even when it is sent to several of its addresses. Recipients that match no account stay *pending*: the message is delivered to them as soon as an account that gets their address is created. A message is `pending` until every recipient has received it, `delivered` after, and the queue tells which account got it for each recipient.

Messages stay in the queue after delivery. Deleting a message from the queue also deletes it from the mailboxes; deleting it from a mailbox leaves it in the queue.

### Accounts at startup

`serve` creates the accounts of its configuration when it starts, or updates their password if it changed, and delivers them the messages waiting in the queue. The accounts created with the API or the CLI stay as they are. Give them, as `address:password`, in any of these:

```sh
POSTICHE_ACCOUNTS='*:secret,bob@example.com:pw' postiche serve   # separated by commas or new lines
postiche serve --account '*:secret' --account bob@example.com:pw  # added to the others
```

```yaml
accounts:
  - address: "*@example.com"
    password: secret
  - bob@example.com:pw
```

The password is what follows the first colon; with `POSTICHE_ACCOUNTS`, it cannot contain a comma.

### CLI

The commands below talk to a running `postiche serve` through the API. They read the same configuration: by default they reach the API at `http://` and `api.address`, with `api.token`; `--api-url` (or `api.url`) points them elsewhere. Every command takes `--json` to print the API's JSON.

| Command                                         | Description                                                  |
| ----------------------------------------------- | ------------------------------------------------------------ |
| `account list`                                  | List the accounts                                            |
| `account add <address> [-p password]`           | Create an account, or a catch-all: `'*@example.com'`, `'*'`  |
| `account show <address>`                        | Show an account and its mailboxes                            |
| `account rm <address>...`                       | Delete accounts and their mailboxes                          |
| `queue list [--status pending\|delivered] [-n 100]` | List the messages received over SMTP                    |
| `queue show <id>` · `queue raw <id>`            | Show a queued message, decoded or as received                |
| `queue rm <id>...` · `queue purge`              | Delete queued messages, or all of them                       |
| `mail list <address> [--unseen]`                | List the messages of a mailbox                               |
| `mail show <address> <uid>` · `mail raw ...`    | Show a message, decoded or as received                       |
| `mail fetch <address>`                          | Print the new messages and mark them as seen                 |
| `mail rm <address> <uid>...`                    | Delete messages from a mailbox                               |

The `mail` commands work on `INBOX`, or on another mailbox with `-m <mailbox>`. `account add` asks for the password, or reads it from `--password` or stdin. Quote the catch-all addresses, or the shell expands the `*`.

### IMAP

Log in with the address and password of an account. An address without an account logs in to the catch-all that gets its messages, with the catch-all's password: `alice@example.com` opens the mailbox of `*@example.com`. (Some clients cannot send a `*` in a login.) The server supports what a mail client needs to read mail: mailboxes (`CREATE`, `DELETE`, `RENAME`, `LIST`, `STATUS`, `SUBSCRIBE`), `SELECT`/`EXAMINE`, `FETCH`, `SEARCH`, `STORE`, `COPY`, `MOVE`, `APPEND`, `EXPUNGE` and `IDLE`. There are no special-use mailboxes (`Sent`, `Trash`…): create them if your client needs them.

### API

JSON over HTTP, under `/api`. Errors are `{"error": "..."}` with a 4xx or 5xx status.

| Request                                                       | Description                                                       |
| ------------------------------------------------------------- | ----------------------------------------------------------------- |
| `GET /api/queue?status=pending\|delivered&limit=100`          | List the queue, most recent first                                 |
| `GET /api/queue/{id}`                                         | Show a queued message, decoded (text, HTML, attachments, headers) |
| `GET /api/queue/{id}/raw`                                     | Download a queued message as received (`message/rfc822`)          |
| `DELETE /api/queue/{id}` · `DELETE /api/queue`                | Delete one message, or all of them                                |
| `GET /api/accounts`                                           | List the accounts                                                 |
| `POST /api/accounts`                                          | Create an account: `{"address": "...", "password": "..."}`        |
| `GET /api/accounts/{address}`                                 | Show an account and its mailboxes                                 |
| `DELETE /api/accounts/{address}`                              | Delete an account and its mailboxes                               |
| `POST /api/accounts/{address}/fetch?mailbox=INBOX`            | Fetch new mail: return the unseen messages and mark them as seen  |
| `GET /api/accounts/{address}/mailboxes`                       | List the mailboxes, with their counts                             |
| `GET /api/accounts/{address}/mailboxes/{mailbox}/messages`    | List the messages of a mailbox (`?unseen=true` for the new ones)  |
| `GET .../mailboxes/{mailbox}/messages/{uid}`                  | Show a message, decoded                                           |
| `GET .../mailboxes/{mailbox}/messages/{uid}/raw`              | Download a message as received                                    |
| `DELETE .../mailboxes/{mailbox}/messages/{uid}`               | Delete a message from a mailbox                                   |

For example, to test a sign-up email:

```sh
curl -X POST localhost:8025/api/accounts -d '{"address":"bob@example.com","password":"secret"}'
# ... your application sends the email to bob@example.com ...
curl -X POST localhost:8025/api/accounts/bob@example.com/fetch
```

## Configuration

Settings are read, by order of precedence, from the flags, the `POSTICHE_*` environment variables, a `postiche.yml` file and the defaults. The file is looked up in `.`, `~/.config/postiche` and `/etc/postiche`, or given with `--config`. See [`postiche.example.yml`](postiche.example.yml) for every setting.

| Setting                         | Flag             | Environment variable              | Default          |
| ------------------------------- | ---------------- | --------------------------------- | ---------------- |
| `store.path`                    | `--store`        | `POSTICHE_STORE_PATH`             | `postiche.db`    |
| `smtp.address`                  | `--smtp-address` | `POSTICHE_SMTP_ADDRESS`           | `127.0.0.1:2525` |
| `smtp.domain`                   | `--smtp-domain`  | `POSTICHE_SMTP_DOMAIN`            | `localhost`      |
| `imap.address`                  | `--imap-address` | `POSTICHE_IMAP_ADDRESS`           | `127.0.0.1:1143` |
| `api.address`                   | `--api-address`  | `POSTICHE_API_ADDRESS`            | `127.0.0.1:8025` |
| `api.token`                     |                  | `POSTICHE_API_TOKEN`              | (no token)       |
| `api.url` (for the CLI)         | `--api-url`      | `POSTICHE_API_URL`                | from `api.address` |
| `smtp.enabled`, `imap.enabled`, `api.enabled` |    | `POSTICHE_SMTP_ENABLED`…          | `true`           |
| `smtp.tls`, `imap.tls` (`cert`, `key`) |           | `POSTICHE_SMTP_TLS_CERT`…         | (no STARTTLS)    |
| `log.level`                     | `--log-level`    | `POSTICHE_LOG_LEVEL`              | `info`           |
| `accounts`                      | `--account`      | `POSTICHE_ACCOUNTS`               | (none)           |
| `log.file.path`                 |                  | `POSTICHE_LOG_FILE_PATH`          | (no log file)    |

> Postiche is meant for development: the API has no authentication unless you set a token, so keep it on `127.0.0.1` or set `api.token` before listening on another address.

## Development

Requires Go 1.27+.

```sh
git clone https://github.com/plivox/postiche && cd postiche
make run ARGS="serve --log-level debug"   # run from source
```

| Command      | Description                                          |
| ------------ | ---------------------------------------------------- |
| `make build` | Build `./postiche`                                   |
| `make test`  | Run the tests                                        |
| `make lint`  | Run golangci-lint (with wsl)                         |
| `make fmt`   | Fix blank lines (wsl) and wrap lines at 80 (golines) |
| `make vet`   | Run `go vet`                                         |

CI runs lint, tests and builds for Linux, macOS and Windows on every push and pull request.

Code layout: `cmd/postiche` (entry point), `internal/cli` (commands), `internal/client` (API client for the CLI), `internal/config` (configuration and logger), `internal/store` (SQLite: accounts, mailboxes, queue), `internal/smtpd` (SMTP server), `internal/imapd` (IMAP server), `internal/api` (HTTP API).

### Releasing

1. Make sure `main` is green in [CI](https://github.com/plivox/postiche/actions/workflows/ci.yml).
2. Tag the version ([semver](https://semver.org)) and push the tag:

   ```sh
   git tag -a v0.2.0 -m "v0.2.0"
   git push origin v0.2.0
   ```

3. The [Release workflow](https://github.com/plivox/postiche/actions/workflows/release.yml) runs [GoReleaser](https://goreleaser.com), which:
   - builds the binaries for Linux, macOS and Windows (amd64, arm64);
   - publishes the GitHub release with archives, checksums and a changelog from the commits;
   - updates the `postiche` cask in [plivox/homebrew-tap](https://github.com/plivox/homebrew-tap).
   - pushes the Docker image to `ghcr.io/plivox/postiche` for `linux/amd64` and `linux/arm64`.

To try the release locally without publishing: `go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean` (output in `dist/`; the images are loaded in Docker with an `-amd64` or `-arm64` suffix).

The cask is pushed with the `HOMEBREW_TAP_GITHUB_TOKEN` secret, a fine-grained token with *Contents: read and write* on `plivox/homebrew-tap`. Renew it before it expires, or the release fails at the Homebrew step.

## Credits

- [go-smtp](https://github.com/emersion/go-smtp), [go-imap](https://github.com/emersion/go-imap) and [go-message](https://github.com/emersion/go-message) for the protocols; the IMAP search is adapted from go-imap's `imapmemserver`
- [modernc.org/sqlite](https://gitlab.com/cznic/sqlite), SQLite without cgo

## License

[GPL-3.0](LICENSE)
