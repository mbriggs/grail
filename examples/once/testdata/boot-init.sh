#!/bin/sh
# Run inside a Linux container with --init and the Grail CLI at /grail.
# Compare Once test/bin/boot_test.rb's adopted child case.
set -eu
cd "$(mktemp -d)"
mkdir jobs
echo 'module demo' > go.mod
cat > main.go <<'GO'
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
)

func main() {
	role := filepath.Base(os.Args[0])
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	if role == "app" {
		// The shell exits first. Its child waits for the test to release it.
		cmd := exec.Command("sh", "-c", `(while ! test -e release; do sleep .05; done) & echo $! > orphan`)
		if err := cmd.Run(); err != nil {
			panic(err)
		}
	}
	if err := os.WriteFile(role, []byte(fmt.Sprint(os.Getpid())), 0600); err != nil {
		panic(err)
	}
	<-stop
	fmt.Println(role, "drained")
}
GO
cp main.go jobs/
/grail server --worker ./jobs > events &
server=$!
until test -s app && test -s worker; do kill -0 "$server"; sleep .05; done
pid=$(cat orphan)
grep -Eq '^PPid:[[:space:]]+1$' "/proc/$pid/status"
touch release
for i in $(seq 1 100); do
	test -e "/proc/$pid" || break
	sleep .05
done
if test -e "/proc/$pid"; then
	echo "PID 1 did not reap the orphan" >&2
	exit 1
fi
kill -0 "$(cat app)" "$(cat worker)"
kill -TERM "$server"
wait "$server"
test "$(sort events)" = "$(printf 'app drained\nworker drained')"
