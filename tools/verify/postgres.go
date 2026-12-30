package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const databasePackages = "./internal/testdb ./record ./record/pg ./schema ./job ./cache ./cable ./actioncable ./migrate ./mailer ./mailbox ./oauth ./mcp ./examples/campfire/chat ./examples/store/..."

// durable runs the database packages on a server set up like production's, in a container.
func durable(r runner) (err error) {
	if err = r.run("docker", "build", "-t", "grail-postgres:local", "tools/verify/postgres"); err != nil {
		return err
	}
	password, id := rand.Text(), "grail-postgres-"+rand.Text()
	if err = r.with("PASSWORD="+password).run("docker", "run", "-d", "--name="+id, "--shm-size=1g", "-e", "PASSWORD", "-p", "127.0.0.1::5432", "-p", "127.0.0.1::6432", "grail-postgres:local"); err != nil {
		return err
	}
	defer func() {
		end := r
		end.ctx = context.WithoutCancel(r.ctx)
		if err != nil {
			err = errors.Join(err, end.run("docker", "logs", "--tail=200", id))
		}
		err = errors.Join(err, end.run("docker", "rm", "-f", "-v", id))
	}()
	return r.useContainer(id, password)
}

func (r runner) useContainer(id, password string) error {
	direct, err := r.read("docker", "port", id, "5432/tcp")
	if err != nil {
		return err
	}
	pool, err := r.read("docker", "port", id, "6432/tcp")
	if err != nil {
		return err
	}
	pool = "postgres://grail:" + password + "@" + pool + "/postgres?sslmode=disable"
	if err := r.waitFor(pool); err != nil {
		return err
	}
	certificate := filepath.Join(r.tmp, "server.crt")
	if err := r.run("docker", "cp", id+":/tmp/db/server.crt", certificate); err != nil {
		return err
	}
	direct = "postgres://grail:" + password + "@" + direct + "/postgres?sslmode=verify-full&sslrootcert=" + certificate
	return durableTests(r.withoutReferences().with("GRAIL_TEST_EPHEMERAL=1", "GRAIL_TEST_URL="+direct, "GRAIL_POOL_URL="+pool, "UPGRADE_URL="+direct, "UPGRADE_POOL="+pool))
}

func (r runner) waitFor(url string) error {
	for range 30 {
		if version, err := r.read("psql", url, "-XAtc", "SHOW server_version"); err == nil && version != "" {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("PostgreSQL didn't start within 30 seconds")
}

func durableTests(r runner) error {
	if err := r.goTest(nil, "-race", "-tags=pooltest", "-run=^TestTransactionPool$", "-count=1", "./record/pg"); err != nil {
		return err
	}
	// Both programs are this one. The pooler is what's new.
	dir := filepath.Join(r.tmp, "pooled")
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := r.run("go", "test", "-race", "-c", "-o", filepath.Join(dir, "new"), upgradeTests); err != nil {
		return err
	}
	if err := os.Symlink("new", filepath.Join(dir, "old")); err != nil {
		return err
	}
	if err := deploy(r, dir); err != nil {
		return err
	}
	// Other schedules each day, and the same ones for whoever repeats a failure.
	seed := os.Getenv("GRAIL_SIM_SEED")
	if seed == "" {
		seed = fmt.Sprint(time.Now().UTC().Unix() / 86400 * 1000)
	}
	_, _ = fmt.Fprintf(r.log, "GRAIL_SIM_SEED=%s\n", seed)
	r = r.with("GRAIL_PLANNER_SCALE=large", "GRAIL_SIM_SEED="+seed, fmt.Sprintf("GRAIL_SIM_RUNS=%d", 250*r.times))
	return r.goTest(live, append(strings.Fields("-race -shuffle=on -count=1 -parallel=4 -p=3 -timeout="+(time.Duration(r.times)*45*time.Minute).String()), strings.Fields(databasePackages)...)...)
}
