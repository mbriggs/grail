package accounts

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
)

func publicAnswer(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}

func TestPushEndpoint(t *testing.T) {
	t.Parallel()
	// Invalid endpoints must fail before registration opens a transaction.
	register := func(ctx context.Context, endpoint string, lookup LookupIP) error {
		s := PushSubscription{Endpoint: endpoint, P256dhKey: "key", AuthKey: "auth"}
		return s.Register(ctx, nil, "", lookup)
	}
	t.Run("lookup budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			s := PushSubscription{Endpoint: "https://web.push.apple.com/device"}
			start := time.Now()
			err := register(ctx, s.Endpoint, func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			})
			if !errors.Is(err, ErrPushEndpoint) || time.Since(start) != 5*time.Second || ctx.Err() != nil {
				t.Fatal(err, time.Since(start), ctx.Err())
			}
		})
	})
	ctx := t.Context()
	for _, host := range []string{"jmt17.google.com", "fcm.googleapis.com", "Updates.Push.Services.Mozilla.com", "web.push.apple.com:443", "db.notify.windows.com"} {
		s := PushSubscription{Endpoint: "https://" + host + "/receive"}
		if ip, err := PushProviders(publicAnswer).Resolve(ctx, s.Endpoint); err != nil || ip.String() != "8.8.8.8" {
			t.Fatal(host, ip, err)
		}
	}
	for _, endpoint := range []string{"", "http://fcm.googleapis.com", "https://badfcm.googleapis.com", "https://fcm.googleapis.com.example.org", "https://x@fcm.googleapis.com", "https://fcm.googleapis.com:444", "https://fcm.googleapis.com/#secret"} {
		err := register(ctx, endpoint, func(context.Context, string, string) ([]netip.Addr, error) {
			t.Fatal("looked up", endpoint)
			return nil, nil
		})
		if !errors.Is(err, ErrPushEndpoint) {
			t.Fatal(endpoint, err)
		}
	}
	for _, answer := range []string{"", "127.0.0.1", "169.254.169.254", "168.63.129.16", "100.64.0.1", "192.168.0.1", "::1", "::ffff:10.1.1.1", "fc00::1", "2001:db8::1", "fe80::1%en0"} {
		err := register(ctx, "https://web.push.apple.com/x", func(context.Context, string, string) ([]netip.Addr, error) {
			if answer == "" {
				return nil, errors.New("not found")
			}
			return []netip.Addr{netip.MustParseAddr(answer)}, nil
		})
		if !errors.Is(err, ErrPushEndpoint) {
			t.Fatal(answer, err)
		}
	}
}

func TestPushRegistration(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(4)
	s := PushSubscription{Endpoint: "https://fcm.googleapis.com/test", P256dhKey: "123", AuthKey: "456", UserAgent: "first"}
	// Both tabs have started validation before either can take the writer.
	waiting := make(chan struct{}, 2)
	resume := make(chan struct{})
	results := make(chan error, 2)
	lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		waiting <- struct{}{}
		select {
		case <-resume:
			return publicAnswer(ctx, network, host)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	for range 2 {
		go func() { results <- s.Register(ctx, records, token, lookup) }()
	}
	for range 2 {
		select {
		case <-waiting:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(resume)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE push_subscriptions SET updated_at=1"); err != nil {
		t.Fatal(err)
	}
	s.UserAgent = "second"
	if err := s.Register(ctx, records, token, publicAnswer); err != nil {
		t.Fatal(err)
	}
	rows, err := PushSubscriptions.All(ctx, records)
	if err != nil || len(rows) != 1 || rows[0].UserAgent != "first" || rows[0].UpdatedAt <= 1 || rows[0].UserID != 1 {
		t.Fatal("duplicate or replaced subscription", err)
	}
	// The logout must finish inside the resolver, before the save. The same
	// request must neither touch the old endpoint nor add a new one.
	stale := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		if signOutErr := SignOut(ctx, events.Store{DB: records}, token, ""); signOutErr != nil {
			t.Fatal(signOutErr)
		}
		return publicAnswer(ctx, network, host)
	}
	if registerErr := s.Register(ctx, records, token, stale); !errors.Is(registerErr, ErrUnauthorized) {
		t.Fatal(registerErr)
	}
	s.Endpoint += "/other"
	if registerErr := s.Register(ctx, records, token, publicAnswer); !errors.Is(registerErr, ErrUnauthorized) {
		t.Fatal(registerErr)
	}
	after, err := PushSubscriptions.All(ctx, records)
	if err != nil || len(after) != 1 || after[0].UpdatedAt != rows[0].UpdatedAt {
		t.Fatal("stale registration", err)
	}
}

func TestPushRevocation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	s := PushSubscription{Endpoint: "https://web.push.apple.com/one", P256dhKey: "public", AuthKey: "auth"}
	if err := s.Register(ctx, records, token, publicAnswer); err != nil {
		t.Fatal(err)
	}
	s.Endpoint += "/two"
	if err := s.Register(ctx, records, token, publicAnswer); err != nil {
		t.Fatal(err)
	}
	if err := SignOut(ctx, store, token, s.Endpoint); err != nil {
		t.Fatal(err)
	}
	rows, err := PushSubscriptions.All(ctx, records)
	if err != nil || len(rows) != 1 || rows[0].Endpoint == s.Endpoint {
		t.Fatal("device logout", err)
	}
	token, err = SignIn(ctx, records, "ada@example.org", "secret", "")
	if err != nil {
		t.Fatal(err)
	}
	next, err := UpdateProfile(ctx, store, 1, token, ProfileEdit{Password: "new secret", Challenge: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if any, err := PushSubscriptions.Exists(ctx, records); err != nil || any {
		t.Fatal("password rotation", err)
	}
	if err := s.Register(ctx, records, token, publicAnswer); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("revoked device registered", err)
	}
	if err := s.Register(ctx, records, next, publicAnswer); err != nil {
		t.Fatal("new session could not register", err)
	}
	if err := SignOut(ctx, store, next, s.Endpoint); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(2,'https://web.push.apple.com/x','key','auth','test',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := Deactivate(ctx, store, 1, 2); err != nil {
		t.Fatal(err)
	}
	if any, err := PushSubscriptions.Exists(ctx, records); err != nil || any {
		t.Fatal("deactivation", err)
	}
}

func TestPushDuringValidation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(2)
	other, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, other)
	s := PushSubscription{Endpoint: "https://fcm.googleapis.com/device", P256dhKey: "key", AuthKey: "auth", UserAgent: "second"}
	foreign := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		_, execErr := other.ExecContext(ctx, `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,?,?,?,'first',1,1)`, s.Endpoint, s.P256dhKey, s.AuthKey)
		if execErr != nil {
			t.Fatal(execErr)
		}
		return publicAnswer(ctx, network, host)
	}
	if registerErr := s.Register(ctx, records, token, foreign); registerErr != nil {
		t.Fatal(registerErr)
	}
	rows, err := PushSubscriptions.All(ctx, records)
	if err != nil || len(rows) != 1 || rows[0].UserAgent != "first" || rows[0].UpdatedAt <= 1 {
		t.Fatal("missed competing registration", err)
	}
	s.Endpoint += "/new"
	logout := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		if err := SignOut(ctx, events.Store{DB: records}, token, ""); err != nil {
			t.Fatal(err)
		}
		return publicAnswer(ctx, network, host)
	}
	if err := s.Register(ctx, records, token, logout); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if count, err := PushSubscriptions.Count(ctx, records); err != nil || count != 1 {
		t.Fatal("registration survived logout", count, err)
	}
}

// Two people can use one browser. Only the one who registered it last gets messages there.
func TestPushChangesHands(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(ctx, `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(2,'https://web.push.apple.com/shared','old','old','',1,1),(2,'https://web.push.apple.com/own','old','old','',1,1)`); err != nil {
		t.Fatal(err)
	}
	s := PushSubscription{Endpoint: "https://web.push.apple.com/shared", P256dhKey: "public", AuthKey: "auth"}
	if err := s.Register(ctx, records, token, publicAnswer); err != nil {
		t.Fatal(err)
	}
	rows, err := PushSubscriptions.Order(PushSubscriptions.ID.Asc()).All(ctx, records)
	if err != nil || len(rows) != 2 || rows[0].UserID != 2 || rows[0].Endpoint != "https://web.push.apple.com/own" || rows[1].UserID != 1 {
		t.Fatal(rows, err)
	}
}
