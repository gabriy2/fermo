# fermo

A minimal service that **stops** running Docker containers and **starts** them
again through two webhooks. It remembers which containers it stopped: on start
it only restarts those, never the ones that were already stopped on purpose.

Built to shut services down during a backup (e.g. ZeroByte/restic) and bring
them back right after.

- static Go binary in a `scratch` image: ~8 MB, instant startup
- no dependencies, talks directly to the Docker socket
- `linux/amd64` and `linux/arm64` images

## Quick start

```yaml
services:
  fermo:
    image: ghcr.io/gabriy2/fermo:latest
    container_name: fermo
    restart: unless-stopped
    environment:
      IGNORE: "zerobyte,traefik"
      TOKEN: "a-long-random-string"
    ports:
      - "8080:8080"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - fermo-data:/data

volumes:
  fermo-data:
```

## Webhooks

| Method | Path              | Effect                                                    |
|--------|-------------------|-----------------------------------------------------------|
| POST   | `/<TOKEN>/stop`   | stops every running container except those in `IGNORE`    |
| POST   | `/<TOKEN>/start`  | starts only the containers stopped by `/stop`             |

```bash
curl -X POST http://fermo:8080/<TOKEN>/stop
curl -X POST http://fermo:8080/<TOKEN>/start
```

The response is JSON listing the affected containers. On failure the status
code is `500`, so the caller (e.g. ZeroByte) can abort the backup instead of
copying inconsistent data. Containers that fail to start stay in the list, and
calling `/start` again retries them.

Calling `/stop` or `/start` twice in a row is safe.

## Configuration

| Variable        | Default                 | Description                                              |
|-----------------|-------------------------|----------------------------------------------------------|
| `IGNORE`        | —                       | container names that must never be stopped, comma separated |
| `TOKEN`         | —                       | secret path segment; without it the webhooks are `/stop` and `/start` |
| `STOP_TIMEOUT`  | `30`                    | seconds each container gets before being killed          |
| `PORT`          | `8080`                  | HTTP port                                                |
| `STATE_FILE`    | `/data/stopped.json`    | where the list of stopped containers is saved            |
| `DOCKER_SOCKET` | `/var/run/docker.sock`  | path to the Docker socket                                |

The fermo container never stops itself. Mount a volume on `/data` so the list
survives even if fermo is recreated between `/stop` and `/start`.

> Access to the Docker socket means full control of the host: never expose the
> port to the Internet and always set a `TOKEN`.

## Local build

```bash
docker build -t fermo .
```
