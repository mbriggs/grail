FROM postgres:18-trixie
RUN apt-get update && apt-get install -y --no-install-recommends pgbouncer openssl && rm -rf /var/lib/apt/lists/*
COPY serve.sh /serve.sh
USER postgres
WORKDIR /tmp
ENTRYPOINT ["sh", "/serve.sh"]
