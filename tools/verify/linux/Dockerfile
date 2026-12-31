ARG GO
FROM golang:${GO}-trixie AS go
FROM postgres:18-trixie
# The race detector needs a C compiler, and some tests need curl and Node.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl ffmpeg gcc git libc6-dev nodejs tzdata && rm -rf /var/lib/apt/lists/* && install -d -o postgres /cache
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:/usr/lib/postgresql/18/bin:/usr/bin:/bin GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false GOCACHE=/cache/go HOME=/cache/home
# Another user owns the mounted checkout, and nobody can write to it.
ENV GIT_OPTIONAL_LOCKS=0 GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=safe.directory GIT_CONFIG_VALUE_0=*
USER postgres
ENTRYPOINT []
