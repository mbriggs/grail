package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

const durablePackages = "./internal/testdb ./record ./record/pg ./schema ./job ./cache ./cable ./actioncable ./migrate ./mailer ./mailbox ./oauth ./mcp ./examples/campfire/chat ./examples/store/..."

// Compile the race binaries once before containers compete to fill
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
	args := []string{"run", "--init", "--shm-size=1g", "-e", "GRAIL_VERIFY_INNER=1", "-e", "GOMAXPROCS=2", "-v", "grail-verify-cache:/cache", "-e", "GOCACHE=/cache/build", "-v", root + ":/src:ro"}
	if r.metrics != "" && strings.HasPrefix(mode, "soak-") {
		args = append(args, "-e", "GRAIL_SOAK_METRICS=1")
	}
	if mode != "cold" {
		args = append(args, "-e", "GOMODCACHE=/cache/mod")
	}
	label := mode
	for _, v := range env {
		if major, ok := strings.CutPrefix(v, "GRAIL_PG_MAJOR="); ok && supportedMajor(major) {
			label = "postgres-" + major
		}
		args = append(args, "-e", v)
	}
	if mode == "warm" {
		args = append(args, "--rm", "--entrypoint", "go", "grail-verify:local", "test", "-race", "-c", "-o", "/dev/null")
		return r.setup(runtimeName(), append(args, strings.Fields(durablePackages)...)...)
	}
	// The outer slice supplies the host log and rerun command. Only the
	// container's diagnostics belong in it, not its private JSON paths.
	id := "grail-verify-" + rand.Text()
	args = append(args, "--name="+id)
	return runContainer(r, id, label, append(args, "grail-verify:local", mode))
}

// Keep the stopped container until the host has copied the inner failure
// directory. Each PostgreSQL major has a separate destination.
func runContainer(r runner, id, mode string, args []string) (err error) {
	data, err := r.command(runtimeName(), args...).Output()
	cleanup := r
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), time.Minute)
	defer cancel()
	cleanup.ctx = ctx
	defer func() { err = errors.Join(err, cleanup.setup(runtimeName(), "rm", "-f", id)) }()
	if err == nil && r.metrics != "" && strings.HasPrefix(mode, "soak-") {
		return cleanup.setup(runtimeName(), "cp", id+":/tmp/soak", filepath.Join(r.metrics, mode))
	}
	if err == nil {
		return nil
	}
	var result summary
	if json.Unmarshal(data, &result) != nil || !strings.HasPrefix(result.LogDir, "/tmp/grail-verify-") || path.Clean(result.LogDir) != result.LogDir {
		_, _ = r.out.Write(data)
		return err
	}
	dest := filepath.Join(r.tmp, "containers", mode)
	if mkErr := os.MkdirAll(dest, 0700); mkErr != nil {
		return errors.Join(err, mkErr)
	}
	return errors.Join(err, cleanup.setup(runtimeName(), "cp", id+":"+result.LogDir+"/.", dest))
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

// Each durable container also runs package tests in parallel. Keep at
// most two active, including when another slice shares this wave.
func matrix(r runner, alongside ...task) error {
	return r.parallel(2, append(alongside, postgresTasks()...))
}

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
	compileErr := r.parallel(1, []task{{"compile-100", compile100}})
	soakErr := r.parallel(2, linuxSoaks("2h"))
	return errors.Join(compileErr, soakErr, matrix(r, task{"cold", coldContainer}))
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
	return r.database(func(r runner) error {
		return r.events([]string{"-standalone"}, "-race", "-shuffle=on", "-count=1", "-timeout=30m", all)
	})
}

func deep(r runner) error {
	if err := buildLinux(r); err != nil {
		return err
	}
	// Measure compile budgets alone. Finish mutation builds before starting
	// latency-sensitive soaks, and keep durable writes in the last wave.
	isolated := r.parallel(1, []task{{"bench", bench}, {"controls", controls}})
	first := append(linuxSoaks("15m"), task{"drivers", drivers}, task{"upgrade", upgrade}, task{"formal", formal}, task{"browsers", browsers}, task{"external", external})
	soakErr := r.parallel(4, first)
	// Fuzzing outlasts the whole matrix. A shared limit would leave the
	// PostgreSQL majors one worker and run them in sequence.
	var fuzzErr error
	var fuzzing sync.WaitGroup
	fuzzing.Go(func() { fuzzErr = r.parallel(1, []task{{"fuzz", deepFuzz}}) })
	matrixErr := matrix(r)
	fuzzing.Wait()
	return errors.Join(isolated, soakErr, matrixErr, fuzzErr)
}

// Each target keeps about one CPU busy. Leave half for the database containers.
func deepFuzz(r runner) error {
	r.fuzzJobs = max(2, runtime.NumCPU()/2)
	return replayAndFuzz(r, setting("GRAIL_FUZZTIME", "3m"))
}

func replayAndFuzz(r runner, duration string) error {
	if err := r.events(nil, "-race", "-count=1", "-run=^Fuzz", all); err != nil {
		return err
	}
	return fuzzTime(r, duration)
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
	if err := r.events([]string{"-require", prefix + "record/pg.TestTransactionPool"}, "-race", "-tags=pooltest", "-run=^TestTransactionPool$", "-count=1", "./record/pg"); err != nil {
		return err
	}
	if err := writeKey(r.tmp); err != nil {
		return err
	}
	binary := filepath.Join(r.tmp, "stores")
	if err := r.run("go", "test", "-race", "-c", "-o", binary, "./tools/testdata/upgrade/postgres_test.go", "./tools/testdata/upgrade/pool_test.go", "./tools/testdata/upgrade/current_test.go"); err != nil {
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
