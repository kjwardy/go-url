# Deployment guides

go-url is a Go application with a bundled React frontend and a PostgreSQL database. The application serves HTTP on port `1323` by default and stores URL data and authentication sessions in PostgreSQL.

Choose a deployment guide:

- [Docker container](docker.md) — run the published image and a persistent PostgreSQL container on one host.
- [Docker Compose with PostgreSQL](docker-compose-postgres.md) — run the application and database together with a named data volume.
- [Kubernetes](kubernetes.md) — run the application behind an Ingress and connect it to an external PostgreSQL service.
- [Standalone binary](standalone-binary.md) — build and supervise the application on a Linux host with an external PostgreSQL service.

Existing Compose examples for authentication providers are also available for [Microsoft Entra ID](Azure.md), [Okta](Okta.md), and [LDAP](LDAP.md). See the [authentication overview](../authentication/README.md) for provider-specific settings and security guidance.

## Configuration

At minimum, configure `HOSTS` with the public hostname(s) and `APP_URI` with the canonical URL of the application. The database settings are `POSTGRES_ADDR`, `POSTGRES_DATABASE`, `POSTGRES_USER`, and `POSTGRES_PASS`; use the database host and port reachable from the application, not `localhost` when they run in separate containers or pods. `PORT` defaults to `1323`.

| Variable | Purpose |
| --- | --- |
| `HOSTS` | Comma-separated allowed application hostnames; required. |
| `APP_URI` | Canonical application URL; required. Use the public HTTPS URL when TLS is terminated by a reverse proxy. |
| `PORT` | HTTP listen port; defaults to `1323`. |
| `POSTGRES_ADDR` | PostgreSQL address in `host:port` form; defaults to `localhost:5432`. |
| `POSTGRES_DATABASE` | Database name; defaults to `go`. |
| `POSTGRES_USER` | Database user; defaults to `postgres`. |
| `POSTGRES_PASS` | Database password; defaults to `password`. Set a unique secret outside local development. |
| `DEBUG` | Enables additional logging; defaults to `false`. |
| `JSON_LOGS` | Emits structured API logs to stdout; defaults to `false`. |
| `SERVICE_VERSION` | Version included in structured logs; container images set this automatically. |
| `SERVICE_ENVIRONMENT` | Deployment environment included in structured logs. |
| `OTEL_TRACES_EXPORTER` | Set to `otlp` to export traces; defaults to `none`. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | OTLP/HTTP collector endpoint; defaults to `http://localhost:4318` when exporting traces. |
| `OTEL_SERVICE_NAME` | Optional OpenTelemetry service-name override; defaults to `go-url-api`. |
| `SENTRY_API_DSN` | Optional Sentry DSN for the API. |
| `SENTRY_FRONTEND_DSN` | Optional Sentry DSN for the frontend, written to `public/config.js` by the container entrypoint. |

The [README environment configuration reference](../../README.md#environment-configuration) documents all application variables, including Slack and authentication settings. Do not put credentials in a ConfigMap or a checked-in environment file. Keep database passwords and authentication secrets in a secret manager or an access-restricted secret file.

On startup, the application creates and updates its PostgreSQL schema. Its database role must be able to create and alter tables and create indexes in the target schema (and own existing tables it must alter). Startup fails if schema initialization fails; take a database backup before upgrading.

The application does not configure TLS for its PostgreSQL connection or provide PostgreSQL TLS environment variables. Use a protected network and, where encryption is required, a separately managed encrypted tunnel or database proxy that accepts the application's connection and securely connects to PostgreSQL. HTTPS at the reverse proxy does not encrypt database traffic.

## Reverse proxy and TLS

Terminate TLS at a trusted reverse proxy or ingress controller and set `APP_URI` to the public `https://` origin. Keep the application listener private; the proxy should forward HTTP to the application's internal port and preserve the original `Host`. Do not send credentials or session cookies over public plaintext HTTP.

For a host-level Nginx proxy listening on port `1323` locally, a minimal HTTPS virtual host looks like this (install a valid certificate and key at the indicated paths):

```nginx
server {
    listen 80;
    server_name go.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    server_name go.example.com;

    ssl_certificate     /etc/letsencrypt/live/go.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/go.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:1323;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $remote_addr;
    }
}
```

The example overwrites any client-supplied `X-Forwarded-For` header and assumes Nginx is the only proxy. Only enable `ALLOW_FORWARDED_FOR` when the application is reachable exclusively through trusted proxies, and set `FORWARDED_FOR_TRUST_LEVEL` to match the sanitized proxy chain. This is required only when using forwarded client IPs, such as with `ALLOWED_IPS`. If another proxy precedes Nginx, configure trusted real-IP handling and sanitize the chain for that topology before relying on forwarded addresses.
