# Deliver a password reset

Run the shop and its first background worker together. Capture a real message on disk and use it to change the seller’s password.

## Preview both versions {#preview}

Finish [sign-in](/guides/authentication#seller) first. From either shop directory, run the preview command.

```bash
go run ./cmd/mailers
```

Open the local address it prints. Under **Password reset**, compare **HTML** and **Plain text**. Both should show the same time limit. The link ends in `/passwords/preview/edit`. It cannot reset an account.

The command renders the worker's templates with sample data. It opens no database and sends no mail. To change the wording, edit both files under `domain/password_mailer/` and restart the preview. To show another message, add a named example to [preview.Serve](https://pkg.go.dev/github.com/mbriggs/grail/mailer/preview#Serve) in `cmd/mailers/main.go`. Use synthetic examples throughout.

Stop the preview with Ctrl+C. Continue in the SQLite shop to check a real delivery.

## Prepare the worker {#configuration}

Stop the shop server. Use a shell with OpenSSL and a local test database. Run these commands from the shop directory.

```bash
unset SMTP_ADDRESS
export RESET_KEY="$(openssl rand -hex 32)"
export RESET_ORIGIN=https://shop.example.org
export RESET_FROM="Shop <support@example.org>"
export RESET_OUTBOX="$(mktemp -d)"
echo "$RESET_OUTBOX"
go run ./cmd/passwords check
```

Keep the printed directory path handy. You should see **Password worker configuration is valid.** The check opens the database and loads the mail templates. It sends no email. The private directory takes the place of an SMTP relay for this exercise.

The server needs the key to accept the link. The worker needs the same key to create it. Leave this shell open so both processes inherit the same settings. Running the block again creates a new key and invalidates outstanding links.

## Request the email {#request}

```bash
bin/grail server --worker ./cmd/passwords
```

Open [sign-in](http://127.0.0.1:3000/session/new) and choose **Forgot password?** Enter `seller@example.org` and choose **Send reset link**. The page gives the same answer for every address. Look for a new `.eml` file in the directory you just created.

The link lasts 15 minutes. The clock starts when the worker creates the link. A request waiting in the queue has no link yet.

Follow the request into `domain.RequestReset`. It enqueues a job for the seller. The worker loads the user again and checks that the email address and password digest still match the request. If the seller has already changed their password, the worker skips the old request. Otherwise it creates the link and renders the text and HTML versions in `domain/password_mailer/`. Edit both versions when changing the message. Restart the worker after editing its embedded templates.

## Use the link locally {#local-link}

Open the file in a mail reader to decode the wrapped lines. Copy the link without following it. For this local example only, replace `https://shop.example.org` with `http://127.0.0.1:3000`. Leave the entire path intact.

Open that address. Choose a new password with at least 12 characters and at most 72 bytes. Enter it twice and choose **Update password**.

The email link carries a token so the server can check it before showing the form. The form sends the token back in a hidden field. The update goes to `/passwords` and the server checks the token again. The original link still contains the token, so keep that URL out of access logs.

Sign in with the new password. Open the same reset link again. You should see a request for a new link. Changing the password invalidates previously issued links and ends existing sessions.

Stop both processes with Ctrl+C. Remove the test email from the private directory. Keep reset messages and links out of logs and source control.

## Diagnose delivery {#delivery}

If the sign-in page has no reset link, check that you started the server in the shell with `RESET_KEY`. If the directory stays empty, check the account address, confirm the worker is running and compare the response’s `X-Request-ID` with the worker’s `request_id`. The server and worker must use the same database.

For deployment, set `RESET_ORIGIN` to your actual HTTPS origin and supply a persistent key to both processes. Use one delivery destination. Unset `RESET_OUTBOX` before configuring [SMTP delivery](https://pkg.go.dev/github.com/mbriggs/grail/mailer#OpenDelivery). The check command validates settings without contacting the relay. Verify delivery to a mailbox you control before enabling recovery for customers.
