package accounts

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"net/netip"
	"path/filepath"
	"testing"

	database "github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

// The migration works out networks in SQL, and has to agree with what a request asks for.
func TestNetworkMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const before migrate.Version = 20261229203640
	path := filepath.Join(t.TempDir(), "test.sqlite3")
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{database.Migrations}}
	if err := runner.To(ctx, before); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.OpenPool(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, execErr := db.ExecContext(ctx, query, args...); execErr != nil {
			t.Fatal(execErr)
		}
	}
	exec("INSERT INTO users(id,name,email_address,password_digest) VALUES(1,'Ada','ada@example.org','x'),(2,'Bob','bob@example.org','x')")
	want := map[string]bool{"203.0.113.1": true}
	exec("INSERT INTO bans(user_id,ip_address) VALUES(1,'203.0.113.1')")
	// Zeros in every place exercise each way that an address can be shortened.
	random := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- A fixed seed repeats the same addresses.
	for i := range 1000 {
		raw := netip.MustParseAddr(fmt.Sprintf("%x:%x:%x:%x:%x:%x:%x:%x", random.IntN(2)*0x2001, random.IntN(3)*0xdb8, random.IntN(2)*i, random.IntN(2)*0x10, random.IntN(2), random.IntN(2), random.IntN(2), random.IntN(2))).String()
		if banned(raw) == "" {
			continue // Never stored, such as ::1.
		}
		exec("INSERT OR IGNORE INTO bans(user_id,ip_address) VALUES(1,?)", raw)
		want[banned(raw)] = true
	}
	exec(`INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'shared','a','a','',1,5),(2,'shared','b','b','',1,9),(1,'own','a','a','',1,1),(1,'own','b','b','',1,2)`)
	if err = runner.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	records := sqlite.Wrap(db)
	bans, err := Bans.All(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, ban := range bans {
		got[ban.IPAddress] = true
	}
	if !maps.Equal(got, want) || len(bans) != len(want) {
		for address := range want {
			if !got[address] {
				t.Errorf("no ban on %s", address)
			}
		}
		t.Fatalf("%d bans, want %d", len(bans), len(want))
	}
	if rollbackErr := runner.To(ctx, before); !errors.Is(rollbackErr, migrate.ErrIrreversible) {
		t.Error("rolled back to code that would ignore the bans", rollbackErr)
	}
	if n, countErr := Bans.Count(ctx, records); countErr != nil || int(n) != len(want) || runner.Check(ctx) != nil {
		t.Error("the refused rollback changed something", n, countErr)
	}
	devices, err := PushSubscriptions.Order(PushSubscriptions.ID.Asc()).All(ctx, records)
	if err != nil || len(devices) != 3 || devices[0].UserID != 2 || devices[1].Endpoint != "own" || devices[2].Endpoint != "own" {
		t.Fatal(devices, err)
	}
}
