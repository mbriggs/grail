package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func runtimeName() string {
	if _, err := exec.LookPath("docker"); err != nil {
		return "podman"
	}
	return "docker"
}

func buildLinux(r runner) error {
	return r.parallel(1, []task{{"linux-setup", prepareLinux}})
}

const durablePackages = "./internal/testdb ./record ./schema ./job ./cache ./cable ./actioncable ./migrate ./mailer ./mailbox ./examples/campfire/chat ./examples/store/..."

// Compile the race binaries once before four containers compete to fill
// the same build cache. This does not run any tests or warm the release
// module cache.
func prepareLinux(r runner) error {
	if err := r.setup(runtimeName(), "build", "-t", "grail-verify:local", "tools/verify"); err != nil {
		return err
	}
	return linux(r, "warm")
}

func linux(r runner, mode string, env ...string) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	args := []string{"run", "--rm", "--init", "--shm-size=1g", "-e", "GRAIL_VERIFY_INNER=1", "-e", "GOMAXPROCS=2", "-v", "grail-verify-cache:/cache", "-e", "GOCACHE=/cache/build", "-v", root + ":/src:ro"}
	if mode != "cold" {
		args = append(args, "-e", "GOMODCACHE=/cache/mod")
	}
	for _, v := range env {
		args = append(args, "-e", v)
	}
	if mode == "warm" {
		args = append(args, "--entrypoint", "go", "grail-verify:local", "test", "-race", "-c", "-o", "/dev/null")
		return r.setup(runtimeName(), append(args, strings.Fields(durablePackages)...)...)
	}
	// The outer slice supplies the host log and rerun command. Only the
	// container's diagnostics belong in it, not its private JSON paths.
	cmd := r.command(runtimeName(), append(args, "grail-verify:local", mode)...)
	return cmd.Run()
}

func postgres(r runner) error {
	if v := os.Getenv("GRAIL_PG_MAJOR"); v != "" && !supportedMajor(v) {
		return fmt.Errorf("unsupported PostgreSQL major %q", v)
	}
	if err := buildLinux(r); err != nil {
		return err
	}
	return matrix(r)
}

func matrix(r runner) error { return r.parallel(4, postgresTasks()) }

func postgresTasks() []task {
	var tasks []task
	for major := 15; major <= 18; major++ {
		v := strconv.Itoa(major)
		if os.Getenv("GRAIL_PG_MAJOR") != "" && os.Getenv("GRAIL_PG_MAJOR") != v {
			continue
		}
		tasks = append(tasks, task{"postgres-" + v, func(r runner) error {
			seed := setting("GRAIL_SIM_SEED", fmt.Sprint(time.Now().UTC().Unix()/86400*1000+int64(major-15)*250))
			_, _ = fmt.Fprintf(r.out, "GRAIL_SIM_SEED=%s\n", seed)
			return linux(r, "durable", "PATH=/usr/lib/postgresql/"+v+"/bin:/usr/local/go/bin:/usr/local/bin:/usr/sbin:/usr/bin:/bin", "GRAIL_PG_MAJOR="+v, "GRAIL_SIM_SEED="+seed, "GRAIL_SIM_RUNS="+setting("GRAIL_SIM_RUNS", "250"))
		}})
	}
	return tasks
}

func release(r runner) error {
	status, err := r.command("git", "status", "--porcelain").Output()
	if err != nil || len(status) != 0 {
		return errors.Join(err, errors.New("release requires a clean checkout"))
	}
	if err := buildLinux(r); err != nil {
		return err
	}
	tasks := append(postgresTasks(), linuxSoaks("2h")...)
	tasks = append(tasks, task{"cold", coldContainer}, task{"compile-100", compile100})
	return r.parallel(8, tasks)
}

func compile100(r runner) error { return compile(r, 100) }

func soakVariant(name string) func(runner) error {
	return func(r runner) error {
		if os.Getenv("GRAIL_VERIFY_LINUX") == "1" && os.Getenv("GRAIL_VERIFY_INNER") != "1" {
			if err := prepareLinux(r); err != nil {
				return err
			}
			return linux(r, name, "GRAIL_SOAK="+setting("GRAIL_SOAK", "15m"))
		}
		race := strconv.FormatBool(name == "soak-race")
		return r.database(soakTask(race).work)
	}
}

func linuxSoaks(duration string) []task {
	var tasks []task
	for _, name := range []string{"soak-race", "soak-norace"} {
		tasks = append(tasks, task{name, func(r runner) error {
			return linux(r, name, "GRAIL_SOAK="+duration)
		}})
	}
	return tasks
}

func coldContainer(r runner) error {
	return linux(r, "cold", "GOMODCACHE=/tmp/cold")
}

func cold(r runner) error {
	if os.Getenv("GRAIL_VERIFY_INNER") != "1" {
		if err := prepareLinux(r); err != nil {
			return err
		}
		return coldContainer(r)
	}
	if err := r.run("go", "mod", "download"); err != nil {
		return err
	}
	return r.events([]string{"-standalone"}, "-race", "-shuffle=on", "-count=1", "-timeout=30m", all)
}

func deep(r runner) error {
	if err := buildLinux(r); err != nil {
		return err
	}
	tasks := append(postgresTasks(), linuxSoaks("15m")...)
	tasks = append(tasks, task{"fuzz", deepFuzz}, task{"drivers", drivers}, task{"upgrade", upgrade}, task{"controls", controls}, task{"formal", formal}, task{"bench", bench}, task{"browsers", browsers}, task{"external", external})
	return r.parallel(10, tasks)
}

func deepFuzz(r runner) error {
	if err := r.events(nil, "-race", "-count=1", "-run=^Fuzz", all); err != nil {
		return err
	}
	return fuzzTime(r, "3m")
}

func durable(r runner) (err error) {
	major := os.Getenv("GRAIL_PG_MAJOR")
	if !supportedMajor(major) {
		return errors.New("expected PG 15-18")
	}
	return cluster(r, major, "/usr/lib/postgresql/"+major+"/bin/")
}

func cluster(r runner, major, bin string) (err error) {
	dir := r.tmp + "/db"
	pass := rand.Text()
	if err = os.WriteFile(r.tmp+"/pass", []byte(pass+"\n"), 0600); err != nil {
		return err
	}
	if err = r.setup(bin+"initdb", "-D", dir, "-U", "grail", "--auth-local=trust", "--auth-host=scram-sha-256", "--pwfile="+r.tmp+"/pass", "-E", "UTF8", "--locale=en_US.UTF-8", "--locale-provider=icu", "--icu-locale=en-US"); err != nil {
		return err
	}
	if err = r.setup("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1", "-keyout", dir+"/server.key", "-out", dir+"/server.crt"); err != nil {
		return err
	}
	opts := "-k " + r.tmp + " -h 127.0.0.1 -p 55432 -c ssl=on -c fsync=on -c synchronous_commit=on -c autovacuum=on -c timezone=America/Toronto -c max_connections=250"
	if err = r.setup(bin+"pg_ctl", "-D", dir, "-l", r.tmp+"/log", "-w", "start", "-o", opts); err != nil {
		return err
	}
	defer func() {
		cleanup := r
		cleanup.ctx = context.WithoutCancel(r.ctx)
		err = errors.Join(err, cleanup.setup(bin+"pg_ctl", "-D", dir, "-m", "fast", "-w", "stop"))
	}()
	return pooled(r, major, pass, dir)
}

func pooled(r runner, major, pass, dir string) error {
	direct := "postgres://grail:" + pass + "@127.0.0.1:55432/postgres?sslmode=verify-full&sslrootcert=" + dir + "/server.crt"
	pool := "postgres://grail:" + pass + "@127.0.0.1:56432/postgres?sslmode=disable"
	if err := poolConfig(r, pass); err != nil {
		return err
	}
	proxy := r.command("pgbouncer", r.tmp+"/pool.ini")
	if err := proxy.Start(); err != nil {
		return err
	}
	defer func() { _ = proxy.Process.Kill(); _ = proxy.Wait() }()
	r = r.with("GRAIL_TEST_URL="+direct, "GRAIL_TEST_EPHEMERAL=1", "GRAIL_PLANNER_SCALE=large", "GRAIL_POOL_URL="+pool, "GRAIL_UPGRADE_URL="+direct, "GRAIL_UPGRADE_POOL="+pool)
	for range 10 {
		result, err := r.command("psql", pool, "-XAtc", "select current_setting('server_version_num')::int / 10000").Output()
		if err == nil && string(bytes.TrimSpace(result)) == major {
			return durableTests(r)
		}
		time.Sleep(time.Second)
	}
	return errors.New("PgBouncer failed version check")
}

func supportedMajor(major string) bool {
	return major == "15" || major == "16" || major == "17" || major == "18"
}

func poolConfig(r runner, pass string) error {
	if err := os.WriteFile(r.tmp+"/users", []byte(fmt.Sprintf("\"grail\" \"%s\"\n", pass)), 0600); err != nil {
		return err
	}
	cfg := `[databases]
postgres = host=127.0.0.1 port=55432 dbname=postgres
[pgbouncer]
listen_addr = 127.0.0.1
listen_port = 56432
unix_socket_dir = $tmp
auth_type = scram-sha-256
auth_file = $tmp/users
pool_mode = transaction
server_tls_sslmode = verify-full
server_tls_ca_file = $tmp/db/server.crt
default_pool_size = 2
`
	return os.WriteFile(r.tmp+"/pool.ini", []byte(strings.ReplaceAll(cfg, "$tmp", r.tmp)), 0600)
}

func durableTests(r runner) error {
	if err := r.events([]string{"-require", prefix + "record.TestTransactionPool"}, "-race", "-tags=pooltest", "-run=^TestTransactionPool$", "-count=1", "./record"); err != nil {
		return err
	}
	if err := writeKey(r.tmp); err != nil {
		return err
	}
	binary := filepath.Join(r.tmp, "stores")
	if err := r.run("go", "test", "-race", "-c", "-o", binary, "./tools/testdata/upgrade/postgres_test.go", "./tools/testdata/upgrade/pool_test.go"); err != nil {
		return err
	}
	cmd := r.with("PHASE=pool", "UPGRADE_CHAIN=0").command("go", "tool", "test2json", "-p", "stores", binary, "-test.v=test2json", "-test.timeout=2m")
	cmd.Dir = r.tmp
	if err := r.check(cmd, []string{"-no-skips", "-require", "stores.TestPostgresUpgrade stores.TestPooledHistory"}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(r.out, "GRAIL_SIM_SEED=%s GRAIL_SIM_RUNS=%s\n", os.Getenv("GRAIL_SIM_SEED"), os.Getenv("GRAIL_SIM_RUNS"))
	return r.events(nil, strings.Fields("-race -shuffle=on -count=1 -timeout=45m -parallel=4 -p=3 "+durablePackages)...)
}
