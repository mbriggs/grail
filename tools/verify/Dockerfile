FROM golang:1.27.5-bookworm AS toolchain
FROM postgres:18-bookworm
COPY --from=toolchain /usr/local/go /usr/local/go
RUN apt-get update && apt-get install -y --no-install-recommends \
    build-essential git ca-certificates ffmpeg pgbouncer openssl \
    postgresql-15 postgresql-16 postgresql-17 && rm -rf /var/lib/apt/lists/*
ENV PATH=/usr/local/go/bin:$PATH HOME=/tmp/home GOPATH=/tmp/go
RUN mkdir -p /cache/build /cache/mod && chown -R postgres:postgres /cache
USER postgres
WORKDIR /src
ENTRYPOINT ["go","run","./tools/verify"]
