# Upgrade Guide

Language: [简体中文](upgrade.zh-CN.md)

> [!TIP]
> - **For users**: Stop client sync and back up `config/` and `storage/` before upgrading (for external databases, back up every user database too). After upgrading, check `data.status` and `data.database` from `/api/health`, then sign in to WebGUI and verify sync.
> - **For AI assistants**: Do not delete the old container, binary or data volumes first; confirm the deployment method and backup. On failure preserve logs and state. A rollback must restore the database backup as well as the old binary. Never print real keys, tokens or database passwords into commands or commits.

This guide applies to version 3.7.0. Upgrading means replacing the server program/image while keeping configuration and data. Client compatibility (Obsidian plugin, CLI, etc.) depends on each client's release notes; upgrading the server does not upgrade clients.

## Check the current version

- Binary: run `./fast-note-sync-service version` (prints `v<version> ( Git:<commit> ) BuidTime:<build time>`; `BuidTime` is spelled that way).
- Running service: `curl -sS http://127.0.0.1:9000/api/health` and read `data.version`. The endpoint always returns HTTP 200, so inspect the JSON: healthy means `code:1`, `status:true`, `data.status:"healthy"`, `data.database:"connected"`; if the main database probe fails it returns `code:0`, `status:false`, `data.status:"unhealthy"`, `data.database:"error"` (still HTTP 200).
- The WebGUI update entry also shows the current version and checks available releases. In-process upgrade only suits deployments where the process can replace its own binary and restart. With Docker, pull a new image instead.

## Before upgrading: stop writes and back up

1. **Pause writes and stop the service**: pause/exit syncing clients first, then stop the service (`docker compose stop`, `systemctl stop fast-note.service`, or your launcher's `stop`) so nothing writes during backup.
2. **Back up config and state**: copy the service working directory's `config/` (with `auth-token-key`, `share-token-key`, `lastVersion` and any `.server_uuid`) and `storage/` (SQLite files, attachments, indexes, logs, temp). If `-c` points elsewhere, include that file too.
3. **Back up external databases**: back up the main database and verify that the backups cover every `user_<uid>` database (MySQL) or schema (PostgreSQL). User data remains isolated even when `user-database.type` is empty and the connection settings are inherited from the main database. If you configured a separate instance for user data, check its backups as well.
4. **Record the setup**: current version, launch command/Compose file, ports and mounts, reverse-proxy config, current `pull-source`/image source. Keep the old binary or image ID for rollback.
5. **Preserve identity material**: do not regenerate `auth-token-key`/`share-token-key` or drop `.server_uuid`. Token and share-link signatures include a machine identity; moving hosts, rebuilding containers or losing `.server_uuid` may invalidate existing login tokens and share links.

## Choose an upgrade method

### Docker / Compose

The README uses the official image `haierkeys/fast-note-sync-service:latest`; pin a released version in production rather than tracking `latest` blindly. Minimal self-contained Compose example (adjust data paths):

```yaml
services:
  fast-note-sync-service:
    image: haierkeys/fast-note-sync-service:latest
    container_name: fast-note-sync-service
    restart: unless-stopped
    ports:
      - "9000:9000"
      - "9001:9001" # only needed when webgui-port is configured
    volumes:
      - ./data/config:/fast-note-sync/config
      - ./data/storage:/fast-note-sync/storage
```

The container working directory is `/fast-note-sync`; config and storage must be mounted persistently as above. Upgrade:

```bash
docker compose pull
docker compose up -d
docker compose logs -f --tail=200
```

Do not remove or recreate the `config` and `storage` volumes. If Compose complains about an undefined network, check for a leftover reference from an older example and use a self-contained definition like the one above.

### Binary or system service

1. Stop the service and back up the old binary, `config/` and `storage/`.
2. Replace the binary with the release matching platform/architecture (linux/darwin/windows, amd64/arm64, etc.), keeping launch arguments and working directory unchanged.
3. Start:

```bash
./fast-note-sync-service run -c config/config.yaml
```

`run` also accepts `-d/--dir` (working directory), `-p/--port` and `-m/--mode`; keep `release` in production. With systemd or similar, confirm `WorkingDirectory`, user permissions, config path and ports before restarting.

### One-click installer (Linux / macOS)

The README provides an installer (GitHub by default; add `--cnb` for the CNB mirror):

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/haierkeys/fast-note-sync-service/master/scripts/quest_install.sh)
```

After installation, `fns` manages the service: `fns status`, `fns stop`, `fns start`, `fns update` (latest), `fns install [version]`, `fns uninstall`, etc. Default paths:

| Item | Default path |
| --- | --- |
| Install dir and binary | `/opt/fast-note`, `/opt/fast-note/fast-note-sync-service` |
| Command links | `/usr/local/bin/fns`, `/usr/local/bin/fns-bin` |
| Config file | `/opt/fast-note/config/config.yaml` (existing config is not overwritten) |
| Service log | `/var/log/fast-note.log` (systemd append output) |
| Linux service unit | `/etc/systemd/system/fast-note.service` |
| macOS service unit | `/Library/LaunchDaemons/com.haierkeys.fast-note.plist` |

Back up config and `storage` manually before installing/upgrading. If an old `/storage` directory exists, the script tries to copy its data to `/opt/fast-note/storage` and renames the original to `/storage.bak.<timestamp>` before starting; verify data completeness before removing any backup.

## Automatic migrations on startup and the `upgrade` subcommand

Every startup runs automatic table creation/column sync for the main database and all user databases/schemas, plus versioned migration checks. Normally no separate command is needed. To run it manually while stopped:

```bash
./fast-note-sync-service upgrade -c config/config.yaml
```

The `upgrade` subcommand defaults to the literal path `config/config.yaml`; pass `-c` if your config lives elsewhere or it will read a different file and database. It is safe to run repeatedly.

Versioned data migrations use `config/lastVersion` (always relative to the working directory, not beside an arbitrary `-c` file):

- Missing or empty file falls back to `v0.8.1`; invalid semver also falls back.
- If the running version is not newer than `lastVersion`, versioned migrations are skipped. After running, the current version is written to `config/lastVersion` (write errors are logged only).
- Migrations recorded in `schema_version` are not repeated. There are three versioned migrations in the code:
  - `1.6.4`: on SQLite, rename old history table `user_note_history<uid>` to `user_note_history_<uid>`.
  - `3.3.2`: lowercase emails in the main database `user` table.
  - `3.5.2`: set each user's `backup_config.retention_days` from 0 to the default 10.

Upgrading from recent versions usually only adds columns/tables; upgrading from older versions runs the applicable migrations in version order. Do not edit or delete `schema_version` or `config/lastVersion` to force a rerun.

## Verify after upgrading

1. Check startup logs for migration errors, config validation failures or database connection errors, and the migration completion/skip messages.
2. Query health and inspect fields:

```bash
curl -sS http://127.0.0.1:9000/api/health
```

Expect `code` `1`, `data.status` `healthy`, `data.database` `connected`, and `data.version` at the target version. HTTP 200 alone does not mean healthy.

3. Sign in to WebGUI and confirm accounts, vaults, notes, attachments and settings. Run a small two-device sync with a test note.
4. If you use share links, MCP OAuth, OIDC, Git sync, cloud backup or split ports, smoke-test each; with a reverse proxy, confirm WebSocket sync still connects.
5. Watch logs before resuming all clients and cleaning temporary backups per your retention policy.

## Upgrade notes and behavior changes

- **Tokens and share links**: changing `security.auth-token-key`/`share-token-key` or the machine identity (host move, container rebuild, missing `.server_uuid`) invalidates old login tokens or share links; users sign in again or regenerate links. This is not required for a normal upgrade.
- **Admin and registration semantics**: `user.admin-uid: 0` means unrestricted admin access—any signed-in user can call admin APIs (and local-fs when local storage is enabled). Set it explicitly to the admin UID for multi-user/public deployments. With `admin-uid: 0`, registration is only permitted while no user exists even if `register-is-enable: true`. `register-is-enable` defaults to `false` in code while the sample file says `true`; values already in your config are not rewritten by an upgrade.
- **Check config defaults**: fields missing from your file receive code defaults. For example `log.production`, `ws-parallel-golimit` and `oidc`/`oauth` sections can differ between defaults and the sample. Enabling OAuth/OIDC with missing required fields aborts startup; compare with the [Configuration Reference](configuration.en.md) before upgrading.
- **Cross-platform moves**: keep the storage directory layout intact when moving between platforms and ensure SQLite files and attachments are writable.

## Rollback

1. Stop the new service and keep logs/state.
2. Restore the old binary or image, the full `config/` and `storage/`, and all external database backups (main plus every `user_<uid>` database/schema).
3. Start the old version and verify `/api/health`, login and sync. Once tables/columns or migrations have changed, **do not only revert the binary**; restore the database backup too, or the old version may fail on changed schema/data.
4. If only configuration was wrong and the program did not change, restore the previous config file and restart.

## Related docs

- [Configuration Reference](configuration.en.md)
- [Reverse Proxy and Private-Network Access](reverse-proxy.en.md)
- [Troubleshooting](troubleshooting.en.md)
