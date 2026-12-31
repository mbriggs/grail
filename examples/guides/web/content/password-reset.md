# Deliver a password reset

Run the shop and its first background worker together. Capture a real message on disk and use it to change the seller’s password.

## Preview a reset email {#preview}

[Generate authentication](/guides/authentication#install) in either shop.
You can preview the message before you create a seller or start a worker.

```bash
go run ./cmd/mailers
```

Open the local address the command prints. Under **Password reset**, try
each link. Use your browser’s Back button to return to the list.

| Link | What to check |
| --- | --- |
| HTML | **Reset your password** points to a URL ending in `/passwords/preview/edit`. |
| Plain text | The same URL appears on its own line. Both versions give the seller 15 minutes. |
| Headers | The subject is **Reset your password**. Look for Shop in `From` and `reader@example.org` in `To`. |

The preview uses sample data. It opens no database, sends no mail and
cannot reset an account. The `Message-ID` header identifies the sample
as `<preview@example.org>`.

## Change the wording {#wording}

Open **Plain text**. In `domain/password_mailer/reset.text.grail`,
change “ignore this message” to “you can ignore this email”. Save and
refresh. Open **HTML**. Why does it still show the old wording?

Each version has its own file. Make the same edit in
`domain/password_mailer/reset.html.grail`. Refresh **HTML** to confirm
that the two versions agree.

Try misspelling `data.Lifetime` in the HTML file. Refresh to see
**Preview unavailable**. The terminal identifies the file and the
unknown field. Fix the spelling and refresh again. Restore the original
wording in both files.

To preview a second message, add a named function to
[`preview.Catalog`](https://pkg.go.dev/github.com/mbriggs/grail/mailer/preview#Catalog)
in `cmd/mailers/main.go`. Keep the examples fictional. Restart the
command after editing Go code.

Stop the preview with Ctrl+C. To check a real delivery, return to the SQLite
shop and [create the seller account](/guides/authentication#seller) if you haven’t already.

## Prepare the worker {#configuration}

Stop the shop server. Use a shell with OpenSSL and a local test database. Run these commands from the shop directory.

```bash
unset SMTP_ADDRESS
export RESET_KEY="$(openssl rand -hex 32)"
export RESET_ORIGIN=https://shop.example.org
export RESET_FROM="Shop <support@example.org>"
export MAIL_OUTBOX="$(mktemp -d)"
echo "$MAIL_OUTBOX"
go run ./cmd/worker check
```

Keep the printed directory path handy. You should see **Worker configuration is valid.** The check opens the database and loads the mail templates. It sends no email. The private directory takes the place of an SMTP relay for this exercise.

The server needs the key to accept the link. The worker needs the same key to create it. Leave this shell open so both processes inherit the same settings. Running the block again creates a new key and invalidates outstanding links.

## Request the email {#request}

```bash
bin/grail server --worker ./cmd/worker
```

Open [sign-in](http://127.0.0.1:3000/session/new) and choose **Forgot password?** Enter `seller@example.org` and choose **Send reset link**. The page gives the same answer for every address. Look for a new `.eml` file in the directory you just created.

The link lasts 15 minutes. One address gets at most three emails in that time, whoever asks. The clock starts when the worker creates the link. A request waiting in the queue has no link yet.

Follow the request into `domain.RequestReset`. It enqueues a job for the seller. The worker loads the user again and checks that the email address and password digest still match the request. If the seller has already changed their password, the worker skips the old request. Otherwise it creates the link and renders the text and HTML versions in `domain/password_mailer/`. Edit both versions when changing the message. `bin/grail server` rebuilds the worker when you save a template.

## Use the link locally {#local-link}

Open the file in a mail reader to decode the wrapped lines. Copy the link without following it. For this local example only, replace `https://shop.example.org` with `http://127.0.0.1:3000`. Leave the entire path intact.

Open that address. Choose a new password with at least 12 characters and at most 72 bytes. Enter it twice and choose **Update password**.

The email link carries a token so the server can check it before showing the form. The form sends the token back in a hidden field. The update goes to `/passwords` and the server checks the token again. The original link still contains the token, so keep that URL out of access logs.

Sign in with the new password. Open the same reset link again. You should see a request for a new link. Changing the password invalidates previously issued links and ends existing sessions.

Stop both processes with Ctrl+C. Remove the test email from the private directory. Keep reset messages and links out of logs and source control.

## Diagnose delivery {#delivery}

If the sign-in page has no reset link, check that you started the server in the shell with `RESET_KEY`. If the directory stays empty, check the account address, confirm the worker is running and compare the response’s `X-Request-ID` with the worker’s `request_id`. The server and worker must use the same database.

For deployment, set `RESET_ORIGIN` to your actual HTTPS origin and supply a persistent key to both processes. Use one delivery destination. Unset `MAIL_OUTBOX` before configuring [SMTP delivery](https://pkg.go.dev/github.com/mbriggs/grail/mailer#OpenDelivery). Outside production, also set `MAIL_ONLY_TO` to the addresses that may get mail. The worker won’t start with a relay otherwise. The check command validates settings without contacting the relay. Verify delivery to a mailbox you control before enabling recovery for customers.
