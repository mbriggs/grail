package accounts

import (
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBanAddresses(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	private := []string{"192.168.1.20", "10.0.0.1", "127.0.0.1", "::1", "169.254.1.1", "::ffff:192.168.1.20", "fd12::1", "fe80::1", "not an address", ""}
	public := []string{"203.0.113.1", "::ffff:203.0.113.1", "2001:0db8::1"}
	for _, address := range private {
		if d := WithDevice(ctx, address, "").Value(deviceKey{}).(device); d.address != "" {
			t.Errorf("retained %q", address)
		}
	}
	for _, mixed := range []bool{false, true} {
		db, _ := presenceDB(t)
		records := sqlite.Wrap(db)
		addresses := private
		want := 0
		if mixed {
			addresses = append(addresses, public...)
			want = 2
		}
		// Exercise the ban itself even if stored sessions bypassed WithDevice.
		for i, address := range addresses {
			if _, err := db.ExecContext(t.Context(), "INSERT INTO sessions(user_id,token_digest,expires_at,ip_address) VALUES(2,?,1,?)", i, address); err != nil {
				t.Fatal(err)
			}
		}
		if err := SetBan(ctx, events.Store{DB: records}, 1, 2, true); err != nil {
			t.Fatal(err)
		}
		if user, err := Users.Find(ctx, records, 2); err != nil || user.Status != "banned" {
			t.Fatal(user.Status, err)
		}
		if n, err := Sessions.Where(Sessions.UserID.Eq(2)).Count(ctx, records); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if n, err := Bans.Count(ctx, records); err != nil || int(n) != want {
			t.Errorf("mixed=%t: got %d bans, want %d: %v", mixed, n, want, err)
		}
		for _, address := range public {
			if blocked, err := AddressBlocked(WithDevice(ctx, address, ""), records); err != nil || blocked != mixed {
				t.Errorf("%s blocked=%t: %v", address, blocked, err)
			}
		}
	}
}

func TestBanRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO sessions(user_id,token_digest,expires_at,ip_address) VALUES(2,'member',1,'203.0.113.1');
 CREATE TRIGGER reject_ban BEFORE INSERT ON bans BEGIN SELECT raise(ABORT,'offline'); END`); err != nil {
		t.Fatal(err)
	}
	if err := SetBan(ctx, events.Store{DB: records}, 1, 2, true); err == nil {
		t.Fatal("accepted a failed address ban")
	}
	if user, err := Users.Find(ctx, records, 2); err != nil || user.Status != "active" {
		t.Fatal(user.Status, err)
	}
	if session, err := Sessions.Where(Sessions.UserID.Eq(2)).Sole(ctx, records); err != nil || session.TokenDigest != "member" {
		t.Fatal("lost session", err)
	}
}
