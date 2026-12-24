package web_test

import (
	"context"
	"html"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func checkAccountMail(t *testing.T, m mailer.Message, from, to, subject string, links ...string) {
	t.Helper()
	if m.From.Address != from || len(m.To) != 1 || m.To[0].Address != to || m.Subject != subject {
		t.Fatal("unexpected sender, recipient or subject")
	}
	for _, link := range links {
		if !strings.Contains(m.Body, link) || !strings.Contains(string(m.HTML), `href="`+link+`"`) {
			t.Fatal("missing or inconsistent account link")
		}
	}
}

func TestVerifiedSignup(t *testing.T) {
	ctx := t.Context()
	secret := strings.Repeat("da", 32)
	t.Setenv("RESET_KEY", secret)
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "A&B Lovelace", Email: "ada+chat@example.org", Password: "correct horse"})
	if err != nil {
		t.Fatal(err)
	}
	invite, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	path := "/join/" + invite.Code
	verify := path + "/email_verification"
	admin := signedIn(t, app, token)
	guest := admin.NewSession()
	webtest.AssertRedirect(t, guest.Get(verify, 302), path)
	requestAddress := url.Values{"authenticity_token": {guest.GetToken(path)}, "email_address": {"no-mail@example.org"}}
	webtest.AssertRedirect(t, guest.Post(verify, requestAddress, 302), path)
	settings := url.Values{"_method": {"PATCH"}, "authenticity_token": {admin.GetToken("/account/edit")}, "account[verify_email_addresses]": {"0", "1"}}
	admin.Post("/account", settings, 302)
	rename := url.Values{"_method": {"PUT"}, "authenticity_token": settings["authenticity_token"], "account[name]": {"Team & Co"}}
	admin.Post("/account?account[verify_email_addresses]=0", rename, 302)
	for _, invalid := range []string{" ", "a\rb", "a\tb", strings.Repeat("é", 101)} {
		rename.Set("account[name]", invalid)
		admin.Post("/account", rename, 302)
		if !strings.Contains(admin.Get("/account/edit", 200).Body.String(), accounts.ErrAccountName.Error()) {
			t.Fatal("missing validation error")
		}
	}
	rename["account[name]"] = []string{"first", "second"}
	admin.Post("/account", rename, 400)
	account, err := accounts.Accounts.Find(ctx, records, 1)
	if err != nil || !account.VerifyEmailAddresses || account.Name != "Team & Co" {
		t.Fatal(account, err)
	}
	webtest.AssertRedirect(t, guest.Get(path, 302), verify)
	guest.Get(path+"?verification_token=invalid", 302)
	if bad := guest.Get("/join/invalid/email_verification", 404); bad.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing referrer policy on invalid invitation")
	}
	expired := guest.Get(verify, 200).Body.String()
	if !strings.Contains(expired, "That link has expired") || !strings.Contains(expired, "panel shake") {
		t.Fatal("invalid token did not prompt for a fresh link")
	}
	guest.Post("/join/invalid/email_verification", requestAddress, 404)
	webtest.AssertRedirect(t, admin.Get(verify, 302), "/")
	var message mailer.Message
	sender := accounts.AccountMailer{Origin: "https://campfire.example", From: "team@example.org", Deliver: func(_ context.Context, m mailer.Message) error { message = m; return nil }}
	links, err := accounts.NewMailLinks(secret)
	if err != nil {
		t.Fatal(err)
	}
	poll, err := sender.Poll(records, links)
	if err != nil {
		t.Fatal(err)
	}
	request := func(address, want string) {
		t.Helper()
		csrf := guest.GetToken(verify)
		guest.Post(verify, url.Values{"authenticity_token": {csrf}, "email_address": {address}}, 302)
		body := guest.Get(verify, 200).Body.String()
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q", want)
		}
		if strings.Contains(body, "panel shake") != (want != "Check your email") {
			t.Fatalf("wrong alert style for %q", want)
		}
		if controllertest.HasTag(body, "img", "src", "/assets/check.svg") != (want == "Check your email") {
			t.Fatalf("wrong confirmation icon for %q", want)
		}
	}
	drain := func(expected bool) {
		t.Helper()
		message = mailer.Message{}
		if ok, pollErr := poll(ctx); pollErr != nil || ok != expected {
			t.Fatal(ok, pollErr)
		}
	}
	requestAddress.Add("email_address", "other@example.org")
	webtest.AssertRedirect(t, guest.Post(verify, requestAddress, 302), verify)
	if !strings.Contains(guest.Get(verify, 200).Body.String(), "Enter an email") {
		t.Fatal("expected a prompt for a single address")
	}
	drain(false)
	for _, bad := range []string{"a@example.org,b@example.org", "John <j@example.org>", "bogus"} {
		request(bad, "Enter an email")
		drain(false)
	}
	request("ADA+CHAT@example.org", "Check your email")
	drain(true)
	const base = "https://campfire.example"
	const signIn = "/session/new?email_address=ada%2Bchat%40example.org"
	checkAccountMail(t, message, "team@example.org", "ada+chat@example.org", "You already have an account on Team & Co",
		base+signIn, base+"/session/password_resets/new")
	if !strings.Contains(message.Body, "Hi A&B,") || !strings.Contains(string(message.HTML), "Hi A&amp;B,") {
		t.Fatal("incorrect first name in account reminder")
	}
	if !strings.Contains(html.UnescapeString(guest.Get(signIn, 200).Body.String()), `value="ada+chat@example.org"`) {
		t.Fatal("account reminder lost the address on the sign-in form")
	}
	if strings.Contains(message.Body, "verification_token") || strings.Contains(string(message.HTML), "verification_token") {
		t.Fatal("existing user received signup link")
	}
	request(" Grace@example.org ", "Check your email")
	drain(true)
	_, tail, ok := strings.Cut(message.Body, base)
	link, _, _ := strings.Cut(tail, "\n")
	checkAccountMail(t, message, "team@example.org", "grace@example.org", "Finish joining Team & Co", base+link)
	if !strings.Contains(message.Body, "This link will work for 1 day.") || !strings.Contains(string(message.HTML), "Team &amp; Co") {
		t.Fatal("missing verification lifetime or escaped account name")
	}
	if !ok || !strings.HasPrefix(link, path+"?verification_token=") {
		t.Fatal("missing link")
	}
	ambiguous := link + "&verification_token=other"
	webtest.AssertRedirect(t, guest.Get(ambiguous, 302), verify)
	webtest.AssertRedirect(t, guest.Post(ambiguous, requestAddress, 302), verify)
	page := guest.Get(link, 200)
	if !strings.Contains(page.Body.String(), "grace@example.org") || page.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("unverified page")
	}
	fields := url.Values{"authenticity_token": {webtest.Token(t, page)}, "user[email_address]": {"other@example.org"}, "user[name]": {" "}, "user[password]": {"secret123456"}}
	if got := guest.Post(link, fields, 302).Header().Get("Location"); got != link {
		t.Fatal("rejected signup lost its token")
	}
	retry := guest.Get(link, 200)
	if !strings.Contains(retry.Body.String(), "grace@example.org") {
		t.Fatal("verified email lost after validation failure")
	}
	fields.Set("authenticity_token", webtest.Token(t, retry))
	fields.Set("user[name]", "Grace")
	// Once omits the address from permitted fields once a link proves it.
	fields.Add("user[email_address]", "second@example.org")
	checkLinkFailure(t, db, guest, link, "/join/{code}", fields, invite.Code, strings.TrimPrefix(link, path+"?verification_token="))
	if got := guest.Post(link, fields, 302).Header().Get("Location"); got != "/" {
		t.Fatal("unpermitted email fields interfered with verified registration")
	}
	guest.Get(link, 302)
	// The token verifies an address. It cannot sign in to an existing account.
	replay := admin.NewSession()
	fields.Set("authenticity_token", replay.GetToken(link))
	if got := replay.Post(link, fields, 302).Header().Get("Location"); got != "/session/new?email_address=grace%40example.org" {
		t.Fatal("replay did not require sign-in with the verified address")
	}
	replay.Get("/rooms/1", 302)
	user, err := accounts.Users.Find(ctx, records, 2)
	if err != nil || user.Email() != "grace@example.org" {
		t.Fatal("address substitution", err)
	}
	settings.Set("authenticity_token", guest.GetToken("/rooms/1"))
	settings.Set("account[verify_email_addresses]", "0")
	guest.Post("/account", settings, 403)
	guest = admin.NewSession()
	for i := range 4 {
		if i == 3 {
			request("TEST@example.org", "Too many requests")
			break
		}
		request("test@example.org", "Check your email")
	}
	// Two initial requests and all four attempts above count toward the
	// IP limit. The three malformed addresses were rejected before it.
	for _, address := range []string{"one@example.org", "two@example.org", "three@example.org", "four@example.org"} {
		request(address, "Check your email")
	}
	request("five@example.org", "Too many requests")
	admin.Post("/account/join_code", url.Values{"authenticity_token": {admin.GetToken("/account/edit")}}, 302)
	for range 7 {
		drain(true)
		if len(message.To) > 0 {
			t.Fatal("stale mail")
		}
	}
	drain(false)
	guest.Get(link, 404)
	next, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	guest.Get(strings.Replace(link, path, "/join/"+next.Code, 1), 302)
}

func TestBrowserVerificationRetry(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	if err := accounts.UpdateSettings(t.Context(), sqlite.Wrap(db), 1, accounts.Settings{VerifyEmailAddresses: new(true)}); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "verification-retry", admin, browserInbox(t, db, "grace@example.org", "/join/"))
}

// Both mail forms count a request by IP first, then by recipient. Exercise
// the actual flash and redirect paths against Action Controller's callbacks.
func TestRailsMailLimits(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const trace = `verify 192.0.2.1 Ada@example.org
verify 192.0.2.1 ada@example.org
verify 192.0.2.2 ada@example.org
verify 192.0.2.1 ada@example.org
verify 192.0.2.1 b@example.org
verify 192.0.2.1 c@example.org
verify 192.0.2.1 d@example.org
verify 192.0.2.1 e@example.org
verify 192.0.2.1 f@example.org
verify 192.0.2.1 g@example.org
verify 192.0.2.1 h@example.org
verify 192.0.2.1 i@example.org
verify 192.0.2.2 i@example.org
verify 192.0.2.2 i@example.org
verify 192.0.2.2 i@example.org
verify 192.0.2.2 i@example.org
reset 192.0.2.1 ada@example.org
reset 192.0.2.2 Ada@example.org
reset 192.0.2.1 ada@example.org
reset 192.0.2.2 ada@example.org`
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/actionpack/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "testdata/mail_limits.rb")
	cmd.Stdin = strings.NewReader(trace)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	requests := strings.Split(trace, "\n")
	want := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(want) != len(requests) {
		t.Fatal(string(out))
	}

	t.Setenv("RESET_KEY", strings.Repeat("ab", 32))
	db, _, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	if updateSettingsErr := accounts.UpdateSettings(t.Context(), records, 1, accounts.Settings{VerifyEmailAddresses: new(true)}); updateSettingsErr != nil {
		t.Fatal(updateSettingsErr)
	}
	invite, err := accounts.Invitations.Find(t.Context(), records, 1)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	for i, request := range requests {
		fields := strings.Fields(request)
		post := "/join/" + invite.Code + "/email_verification"
		form := post
		if fields[0] == "reset" {
			post = "/session/password_resets"
			form = post + "/new"
		}
		client := webtest.New(t, app, "https://campfire.example")
		r := webtest.Form(t, "POST", post, url.Values{"authenticity_token": {client.GetToken(form)}, "email_address": {fields[2]}})
		r.RemoteAddr = fields[1] + ":1234"
		webtest.AssertRedirect(t, client.Do(r, 302), form)
		if !strings.Contains(client.Get(form, 200).Body.String(), want[i]) {
			t.Errorf("request %d (%s) expected %q", i+1, request, want[i])
		}
	}
}
