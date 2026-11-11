# web-chat-docker

Web chat in Docker, with an `/admin` page for rooms. GitHub Actions builds the image and publishes it to GitHub Container Registry.

```bash
docker pull ghcr.io/pat-e/web-chat-docker:latest
```

The app listens on port 5000. Chat history is a SQLite file at `/app/instance/chat.db`.

## Run

```bash
cp .env.example .env
# set SECRET_KEY, and ADMIN_PASSWORD if anyone else can open the port
docker compose up -d
```

- Chat: <http://localhost:5000>
- Admin: <http://localhost:5000/admin>

`docker-compose.yml` pulls `ghcr.io/pat-e/web-chat-docker:latest` and keeps the database in the `chat_data` volume.

Without Compose:

```bash
docker run -d --name web-chat \
  -p 5000:5000 \
  -e SECRET_KEY="$(python -c 'import secrets; print(secrets.token_hex(32))')" \
  -e ADMIN_USER=admin \
  -e ADMIN_PASSWORD=choose-one \
  -v web-chat-data:/app/instance \
  ghcr.io/pat-e/web-chat-docker:latest
```

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `SECRET_KEY` | `change-me` | Flask session secret. Set your own. |
| `ADMIN_USER` | `admin` | User for `/admin` when a password is set. |
| `ADMIN_PASSWORD` | empty | HTTP Basic password for `/admin`. Empty means `/admin` is open to anyone who can reach the port. |

`/admin` can create a room, delete the messages in a room, delete a room, or reset the whole chat back to the four default rooms.

## Image tags

Pushes to `main` publish:

- `ghcr.io/pat-e/web-chat-docker:latest`
- `ghcr.io/pat-e/web-chat-docker:sha-<commit>`

A git tag `v1.2.3` also publishes `:1.2.3` and `:1.2`. The image is `linux/amd64` and `linux/arm64`.

The workflow is `.github/workflows/publish.yml`. Pull requests build the image and do not push it.

## Where the code comes from

The chat server is [fytroy/DockerChat](https://github.com/fytroy/DockerChat) at `5bcbab374158c6edca26363ba3b4d6a72274f23c`, kept in `src/`. That repository has no license file. This image adds:

- `admin.py` and `run.py`, the `/admin` page
- `patch_client.py`, so an open browser follows room changes made in admin
- the image build reads `SECRET_KEY` from the environment and turns Flask debug mode off

## Package visibility

The first publish can leave the GHCR package private. `docker pull` then asks for a login. Open the package settings and set **Visibility** to **Public**:

<https://github.com/users/pat-e/packages/container/web-chat-docker/settings>

Later pushes keep that setting. The workflow prints a warning when an anonymous pull does not succeed.
