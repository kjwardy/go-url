# Docker container

This example runs the published application image and PostgreSQL on one Docker host. It keeps PostgreSQL data in a named volume, puts both containers on a private Docker network, and binds the application's published port to loopback for a host-level HTTPS reverse proxy.

## Start the application and database

Create a private network and a named PostgreSQL volume:

```sh
docker network create go-url
docker volume create go-url-postgres
```

Start PostgreSQL. Replace the example password with a unique value and retain it securely; the same value must be supplied to the application:

```sh
docker run -d \
  --name go-url-postgres \
  --network go-url \
  --restart unless-stopped \
  -e POSTGRES_DB=go \
  -e POSTGRES_USER=go_url \
  -e POSTGRES_PASSWORD='replace-with-a-unique-password' \
  -v go-url-postgres:/var/lib/postgresql/data \
  postgres:17
```

Allow PostgreSQL to finish initializing before starting the app (check `docker logs go-url-postgres` or run `docker exec go-url-postgres pg_isready -U go_url -d go`). The app exits if it cannot initialize its database; the restart policy retries it.

Run the app, replacing the image tag with the release you intend to deploy and setting the public hostname and URL:

```sh
docker run -d \
  --name go-url \
  --network go-url \
  --restart unless-stopped \
  -p 127.0.0.1:1323:1323 \
  -e HOSTS=go.example.com \
  -e APP_URI=https://go.example.com \
  -e POSTGRES_ADDR=go-url-postgres:5432 \
  -e POSTGRES_DATABASE=go \
  -e POSTGRES_USER=go_url \
  -e POSTGRES_PASS='replace-with-a-unique-password' \
  -e JSON_LOGS=true \
  kjwardy/go-url:latest
```

The app and database resolve each other by container name on the private network. Do not publish PostgreSQL's port to the host or the internet unless there is a specific operational need and it is appropriately firewalled. `HOSTS` is a comma-separated list; `APP_URI` should be the canonical public URL, even though the proxy-to-app connection is HTTP.

For production, avoid putting secrets directly in shell history. Use an access-restricted environment file, Docker secrets supported by your deployment platform, or a managed secret store. The app reads `POSTGRES_PASS` as an environment variable.

## Reverse proxy and TLS

The application port is bound to host loopback so it is not directly exposed publicly. Configure a host-level reverse proxy to terminate TLS and forward to `http://127.0.0.1:1323`, preserving the public `Host` header. The [deployment overview](README.md#reverse-proxy-and-tls) includes an Nginx example. If the proxy itself runs in Docker, connect it to the private `go-url` network and proxy to `http://go-url:1323`; do not publish the app port publicly.

## Persistence, backups, and upgrades

The named `go-url-postgres` volume persists database files when the database container is replaced. Back up PostgreSQL using a database-aware backup procedure and test restores; a Docker volume is not itself a backup. Keep the volume and database credentials when replacing the app container. PostgreSQL's initialization environment variables apply only to an empty data directory; changing `POSTGRES_PASSWORD` on an existing volume does not rotate the database password.

To upgrade, review the release notes, back up PostgreSQL, pull a specific tested image tag, then replace only the app container:

```sh
docker pull kjwardy/go-url:<version>
docker stop go-url
docker rm go-url
# Repeat the docker run command above with kjwardy/go-url:<version>.
```

Do not use a floating `latest` tag for a controlled production rollout. Upgrade PostgreSQL separately from the app image, following the PostgreSQL major-version upgrade procedure; do not point a new major PostgreSQL image at an old data directory without performing that upgrade.

## Health and logs

The application exposes `GET /health` on its HTTP listener and returns HTTP 200 after startup. Use an HTTP probe or external monitor to check it. This endpoint checks that the HTTP handler responds, not ongoing database health.

View logs with `docker logs -f go-url` and `docker logs -f go-url-postgres`. Configure log rotation or a logging driver appropriate for the host; see [container log rotation](../../README.md#container-log-rotation).
