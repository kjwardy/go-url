# Docker Compose with PostgreSQL

This Compose example runs the app and PostgreSQL on a single Docker host. Compose provides a private service network, waits for PostgreSQL's health check before starting the app, and stores database files in a named volume. The app is published only on host loopback so a host-level reverse proxy can terminate TLS.

Create an `.env` file next to the Compose file and do not commit it:

```dotenv
GO_URL_IMAGE=kjwardy/go-url:latest
GO_URL_HOSTS=go.example.com
APP_URI=https://go.example.com
POSTGRES_DATABASE=go
POSTGRES_USER=go_url
POSTGRES_PASS=replace-with-a-unique-password
```

Set a unique `POSTGRES_PASS` and protect the file with owner-only permissions (for example, `chmod 600 .env`). For controlled production upgrades, pin `GO_URL_IMAGE` to a tested version tag instead of `latest`.

Save the following as `compose.yaml`:

```yaml
services:
  app:
    image: ${GO_URL_IMAGE:-kjwardy/go-url:latest}
    restart: unless-stopped
    ports:
      - "127.0.0.1:1323:1323"
    environment:
      HOSTS: ${GO_URL_HOSTS:?set GO_URL_HOSTS}
      APP_URI: ${APP_URI:?set APP_URI}
      POSTGRES_ADDR: postgres:5432
      POSTGRES_DATABASE: ${POSTGRES_DATABASE:-go}
      POSTGRES_USER: ${POSTGRES_USER:?set POSTGRES_USER}
      POSTGRES_PASS: ${POSTGRES_PASS:?set POSTGRES_PASS}
      JSON_LOGS: "true"
    depends_on:
      postgres:
        condition: service_healthy

  postgres:
    image: postgres:17
    restart: unless-stopped
    environment:
      POSTGRES_DB: ${POSTGRES_DATABASE:-go}
      POSTGRES_USER: ${POSTGRES_USER:?set POSTGRES_USER}
      POSTGRES_PASSWORD: ${POSTGRES_PASS:?set POSTGRES_PASS}
    volumes:
      - postgres-data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U \"$${POSTGRES_USER}\" -d \"$${POSTGRES_DB}\""]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 10s

volumes:
  postgres-data:
```

Start and inspect the services:

```sh
docker compose up -d
docker compose ps
docker compose logs -f app
```

The Compose network lets the app reach PostgreSQL at `postgres:5432`. PostgreSQL has no published host port, and the app's `1323` port is bound to loopback. Configure a host-level reverse proxy to terminate HTTPS and forward to `http://127.0.0.1:1323`, preserving the original host. See the [deployment overview](README.md#reverse-proxy-and-tls) for an Nginx example. For a proxy in another container, attach it to the Compose network and proxy to `http://app:1323`.

## Persistence and upgrades

Compose creates the named `postgres-data` volume and retains it when containers are recreated. Back it up using a PostgreSQL-aware procedure and test restores. `docker compose down` preserves the named volume; `docker compose down -v` removes it and permanently deletes the database data. PostgreSQL's initialization environment variables apply only to an empty data directory; changing `POSTGRES_PASS` in `.env` does not rotate the password in an existing database. Rotate it in PostgreSQL and update the app configuration as a coordinated operation.

Before upgrading, review release notes and back up the database. Change `GO_URL_IMAGE` to a specific tested version, then run:

```sh
docker compose pull app
docker compose up -d app
```

Upgrade the PostgreSQL image separately and follow PostgreSQL's major-version upgrade instructions. Do not replace the database image with a new major version while reusing its data directory without upgrading it.

The app's `/health` endpoint returns HTTP 200 when its HTTP handler responds; it is not a database health check. Compose's database health check verifies PostgreSQL accepts connections during startup. Configure log rotation and external monitoring for production as appropriate.
