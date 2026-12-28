# Configuration

Every option has a sensible default, so `docker compose up -d` works even without a `.env` file. To customize your instance, copy [.env.example](../.env.example) to `.env` next to [docker-compose.yml](../docker-compose.yml), edit what you need, and restart the container.

In `.env`, wrap values containing `$`, `#`, or spaces in single quotes (for example, `APP_TITLE='Our Flat'`).

## Environment variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `APP_TITLE` | `Home Chat` | Name shown in the sidebar, browser tab, and sign-in screen. |
| `CHAT_PASSWORD` | empty | Shared household passphrase (remembered for 1 year per browser). Leave empty for open access on your LAN. Changing it signs out existing browsers. |
| `ADMIN_USER` | `admin` | Username for HTTP Basic auth on `/admin` when `ADMIN_PASSWORD` is set. |
| `ADMIN_PASSWORD` | empty | Password for `/admin`. Leave empty so anyone who can open the chat can also manage rooms. |
| `MAX_UPLOAD_MB` | `25` | Maximum upload size per photo or file, in MB. |
| `PUID` / `PGID` | `1000` / `1000` | Linux UID and GID that own files inside `/data`. Run `id` on your host to check yours. |
| `UMASK` | `002` | Permission mask for newly created files (`002` = user/group read-write, `022` = user read-write). |
| `TZ` | `UTC` | Container timezone (for example, `Europe/Berlin` or `America/New_York`). Chat timestamps are always shown in each browser's local time. |
| `BASE_PATH` | empty | Optional subpath behind a reverse proxy, such as `/chat`. Works whether or not your proxy strips the prefix. |
| `SECRET_KEY` | empty | Signs session cookies. If left empty, a random key is generated once and stored in `/data/.secret`. |

For standalone `docker run` or running from source, you can also set `HOST` (default `0.0.0.0`), `PORT` (default `5000`), and `DATA_DIR` (default `/data`). With Docker Compose, simply change the left port in `5000:5000` if port `5000` is already in use on your host.

## Persistent data (`./data`)

All state lives in a single volume mounted at `/data`:

| Path | Contents |
| --- | --- |
| `./data/chat.db` | SQLite database (WAL mode) with rooms, messages, direct messages, reactions, and read state. |
| `./data/uploads/` | Shared photos, videos, and files. Unused uploads that were never sent are removed automatically after 1–2 hours. |
| `./data/.secret` | Auto-generated cookie signing key (`0600`) when `SECRET_KEY` is left empty. Keep `./data` private. |

## Good to know

- **Household identity (no user accounts).** This app is intentionally built for a trusted home network or shared flat. Use the same name across your phone, tablet, and desktop to keep your DMs and unread badges in sync. Anyone who enters the same name can view those DMs and delete those messages—`CHAT_PASSWORD` keeps outsiders out, not housemates from each other.
- **Renaming vs. switching users.** Clicking **Change name** renames your identity retroactively across your past messages, DMs, and reactions and posts a short notice in those conversations. To switch to another person's name on a shared browser, click **Sign out** first.
- **Brute-force protection.** Ten wrong passwords within 5 minutes temporarily block that IP address on `/login` and `/admin` until the window expires. Behind a reverse proxy, requests share the proxy's source IP.
