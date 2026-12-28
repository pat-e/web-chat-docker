# Migrating from v1.1 (Python) to the Go + Alpine edition

If you are upgrading an existing `web-chat-docker` deployment from the old Python/Flask version (preserved on the `v1.1` branch), both `docker-compose.yml` and `.env` need a few small updates before you pull the new image.

## What changed

| Area | v1.1 (Python/Flask) | New version (Go + Alpine) |
| --- | --- | --- |
| Data volume | `./data:/app/instance` | **`./data:/data`** |
| Environment loading | `env_file: [.env]` | `environment:` using `${VAR:-default}` (Compose still reads `.env` automatically, and works without one) |
| Database (`chat.db`) | SQLAlchemy schema (4 default rooms) | New SQLite WAL schema (`#home`, `#shopping`, `#random`). **Old messages are not migrated.** |
| File ownership | Ran as `root` | Runs as `PUID:PGID` (default `1000:1000`) via `su-exec` |
| `SECRET_KEY` | Required (`change-me` fallback) | Optional — leave empty to auto-generate a strong key in `./data/.secret` |
| `ADMIN_USER` / `ADMIN_PASSWORD` | Supported | Unchanged — your existing values keep working |
| New optional settings | — | `APP_TITLE`, `CHAT_PASSWORD`, `MAX_UPLOAD_MB`, `PUID`, `PGID`, `UMASK`, `TZ`, `BASE_PATH` |
| Port | `5000` | `5000` (unchanged) |

> **What happens to your old `chat.db`?**
> On first start, if `./data/chat.db` uses the old v1.1 tables, the server automatically renames it to `./data/chat-old-<timestamp>.db` and creates a fresh database. Nothing is silently overwritten.

## Step-by-step migration

### 1. Stop the v1.1 container

```sh
docker compose down
```

Optional: make a quick backup of your old data folder if you want to keep a copy of the old history:

```sh
cp -a ./data ./data-v1.1-backup
```

### 2. Update `docker-compose.yml`

Replace the old `env_file` and `/app/instance` mount with the new `/data` mount and `environment` block. Keep your custom host port on the left side of `ports` if you changed `5000` previously (and keep any custom Docker `networks:` you use for Nginx Proxy Manager).

```yaml
services:
  web-chat:
    image: ghcr.io/pat-e/web-chat-docker:latest
    container_name: web-chat
    restart: unless-stopped

    ports:
      - "5000:5000"

    volumes:
      - ./data:/data

    environment:
      PUID: "${PUID:-1000}"
      PGID: "${PGID:-1000}"
      UMASK: "${UMASK:-002}"
      TZ: "${TZ:-UTC}"
      APP_TITLE: "${APP_TITLE:-Home Chat}"
      MAX_UPLOAD_MB: "${MAX_UPLOAD_MB:-25}"
      CHAT_PASSWORD: "${CHAT_PASSWORD:-}"
      ADMIN_USER: "${ADMIN_USER:-admin}"
      ADMIN_PASSWORD: "${ADMIN_PASSWORD:-}"
      BASE_PATH: "${BASE_PATH:-}"
      SECRET_KEY: "${SECRET_KEY:-}"
```

### 3. Update `.env`

Your existing `ADMIN_USER`, `ADMIN_PASSWORD`, and generated `SECRET_KEY` continue to work. Check these points:

- If `SECRET_KEY` is still set to `change-me`, delete that value (`SECRET_KEY=`) so the container generates a random key in `./data/.secret` automatically.
- If you want a shared login passphrase for the household, set `CHAT_PASSWORD`.
- Set `PUID` and `PGID` to match your host user (`id`) if it isn't `1000:1000`, and set `TZ` (for example, `Europe/Berlin`).
- Wrap any value containing `$`, `#`, or spaces in single quotes (for example, `APP_TITLE='Our Flat'`).

Example `.env`:

```dotenv
APP_TITLE='Home Chat'
CHAT_PASSWORD=
ADMIN_USER=admin
ADMIN_PASSWORD=your-existing-admin-password
MAX_UPLOAD_MB=25
PUID=1000
PGID=1000
UMASK=002
TZ=Europe/Berlin
BASE_PATH=
SECRET_KEY=
```

### 4. Pull and start

```sh
docker compose pull
docker compose up -d
```

Check that the container starts cleanly and passes its healthcheck:

```sh
docker compose ps
docker compose logs --tail=30
```

If `./data/chat.db` came from v1.1, you'll see a log line noting that it was moved aside to `chat-old-<timestamp>.db`.

### 5. Check Nginx Proxy Manager (if used)

If you already expose the chat through **Nginx Proxy Manager (NPM)**:

1. Open your Proxy Host in NPM (`Edit`).
2. Under **Details**, make sure **Websockets Support** is turned **ON**. (Without it, live messages and presence won't connect.)
3. Leave **Cache Assets** **OFF**.
4. Under **SSL**, keep your certificate and **Force SSL** enabled as usual — the app reads `X-Forwarded-Proto` from NPM and automatically marks login cookies `Secure`.
5. Keep `BASE_PATH` empty when using a dedicated hostname (like `https://chat.example.com`). Only set `BASE_PATH=/chat` if you serve it from an NPM Custom Location subpath.
6. If large photo or video uploads fail with HTTP `413`, add `client_max_body_size 30m;` under NPM's **Advanced** tab (matching `MAX_UPLOAD_MB`).

The app sends WebSocket keepalive pings every 20–25 seconds, so connections stay alive without changing NPM's default timeout settings.

## Rolling back to v1.1

If you ever need to go back to the old Python version:

1. Stop the container: `docker compose down`
2. Restore the old database: `mv ./data/chat-old-<timestamp>.db ./data/chat.db`
3. Build from the preserved `v1.1` branch (or restore your previous `docker-compose.yml` with `./data:/app/instance`).
