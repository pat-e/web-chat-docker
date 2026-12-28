# Reverse Proxy (Nginx Proxy Manager & nginx)

The chat works cleanly behind a reverse proxy for HTTPS certificates, either on a dedicated subdomain (like `https://chat.example.com`) or under a subpath (like `https://example.com/chat/`).

## Nginx Proxy Manager (NPM)

For a dedicated hostname (recommended):

1. Create or edit a **Proxy Host** in NPM pointing to `http://<host-ip>:5000` (or `http://web-chat:5000` if both containers share a Docker network).
2. Under **Details**, turn **Websockets Support** **ON** and leave **Cache Assets** **OFF**.
3. Under **SSL**, select your certificate and enable **Force SSL** as usual. The server reads `X-Forwarded-Proto` from NPM and automatically marks login cookies `Secure`.
4. Leave `BASE_PATH` empty in `.env`. (Only set `BASE_PATH=/chat` if you serve the chat from an NPM **Custom Location** subpath.)
5. *(Optional)* If large photo or video uploads return HTTP `413`, add `client_max_body_size 30m;` in NPM's **Advanced** tab to match your `MAX_UPLOAD_MB` setting.

Both the server and browser send WebSocket keepalive pings every 20–25 seconds, so connections stay open under NPM's default 60-second proxy timeout without extra configuration.

## Plain nginx (subpath example)

To serve the chat under a subpath such as `https://example.com/chat/`:

1. Set `BASE_PATH=/chat` in `.env`.
2. Bind the container port to localhost in [docker-compose.yml](../docker-compose.yml) (`127.0.0.1:5000:5000`).
3. Forward HTTP and WebSocket upgrades in your nginx site config:

```nginx
location /chat/ {
    proxy_pass http://127.0.0.1:5000;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 30m;
}
```

## Health check

`GET /healthz` (or `${BASE_PATH}/healthz`) always returns `200 OK` without requiring authentication, so Docker healthchecks and reverse-proxy probes work even when `CHAT_PASSWORD` is enabled.
