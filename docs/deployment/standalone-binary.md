# Standalone binary with external PostgreSQL

This guide builds the Go server and React frontend on a Linux build host, then runs them from a dedicated service directory. The binary connects to an external PostgreSQL service; provide a private reachable address, credentials, backups, and database maintenance separately.

## Build and stage the application

Install a Go version compatible with `api/go.mod`, Node.js and Yarn compatible with `frontend/package.json`, then build both components from a clean checkout:

```sh
cd frontend
yarn install --frozen-lockfile
yarn build
cd ..

mkdir -p dist/public
cp -R frontend/build/. dist/public/
(cd api && go build -trimpath -ldflags="-s -w" -o ../dist/server .)
```

The server serves the frontend from the `public` directory relative to its working directory. Deploy both `dist/server` and `dist/public/` together. When building for a different operating system or CPU architecture, set the appropriate Go `GOOS` and `GOARCH` values and build the frontend for the target deployment as needed.

Create a restricted service account and install the application files:

```sh
sudo useradd --system --home-dir /opt/go-url --shell /usr/sbin/nologin go-url
sudo install -d -o root -g go-url -m 0750 /opt/go-url
sudo install -o root -g go-url -m 0750 dist/server /opt/go-url/server
sudo cp -R dist/public /opt/go-url/public
sudo chown -R root:go-url /opt/go-url/public
sudo chmod -R u=rwX,g=rX,o= /opt/go-url/public
```

The service account needs read and execute access to the application files, not ownership or root privileges.

## Configure environment

Create `/etc/go-url/go-url.env` with the basic required values and database settings:

```sh
sudo install -d -o root -g go-url -m 0750 /etc/go-url
sudo install -o root -g go-url -m 0640 /dev/null /etc/go-url/go-url.env
```

Then edit the file:

```dotenv
HOSTS=go.example.com
APP_URI=https://go.example.com
PORT=1323
POSTGRES_ADDR=postgres.example.internal:5432
POSTGRES_DATABASE=go
POSTGRES_USER=go_url
POSTGRES_PASS=replace-with-a-unique-password
JSON_LOGS=true
SERVICE_ENVIRONMENT=production
```

Set a unique database password and restrict the file so only root and the service group can read it:

```sh
sudo chown root:go-url /etc/go-url/go-url.env
sudo chmod 0640 /etc/go-url/go-url.env
```

`HOSTS` and `APP_URI` are required. The application defaults to port `1323` and PostgreSQL at `localhost:5432`; configure the database variables explicitly for an external database. See the [database connectivity notes](README.md#configuration) for schema permissions and the lack of native PostgreSQL TLS configuration. Refer to the [complete environment reference](../../README.md#environment-configuration) for logging, Sentry, Slack, and authentication options. Store authentication secrets in the same protected way and see the [authentication overview](../authentication/README.md).

Unlike the container entrypoint, the standalone binary does not write frontend settings from its environment. The build's `public/config.js` defaults to an empty configuration. To enable frontend Sentry or set its reported version, configure that file during deployment, for example:

```js
window.appConfig = {"SENTRY_FRONTEND_DSN":"https://public-key@sentry.example.com/1","SERVICE_VERSION":"v1.5.0"};
```

This file is served to browsers: do not put secrets in it. Set `SENTRY_API_DSN` and `SERVICE_VERSION` in the service environment separately for the API.

## Supervise with systemd

Create `/etc/systemd/system/go-url.service`:

```ini
[Unit]
Description=go-url URL shortener
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=go-url
Group=go-url
WorkingDirectory=/opt/go-url
EnvironmentFile=/etc/go-url/go-url.env
ExecStart=/opt/go-url/server
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true

[Install]
WantedBy=multi-user.target
```

Load and start the service:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now go-url
sudo systemctl status go-url
sudo journalctl -u go-url -f
```

The service runs as the unprivileged `go-url` account and listens on its configured HTTP port. The application handles `SIGTERM` for graceful shutdown; systemd restarts it after an unexpected failure.

## Reverse proxy, TLS, and operations

Place the service behind an HTTPS reverse proxy. Set `APP_URI` to the public HTTPS origin, restrict the host firewall so clients cannot bypass the proxy, and forward to `http://127.0.0.1:1323` if the proxy shares the host. Configure the proxy to preserve `Host`. The [deployment overview](README.md#reverse-proxy-and-tls) has an Nginx TLS termination example.

The `GET /health` endpoint returns HTTP 200 when the HTTP handler responds; it is useful for monitoring but does not verify ongoing database health. Back up PostgreSQL using a database-aware procedure and test restoration. For upgrades, retain the environment file, back up the database, stage the new binary and frontend together, then restart the service. Keep the previous release artifacts available for rollback.
