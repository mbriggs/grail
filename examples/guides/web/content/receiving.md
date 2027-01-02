# Receive email

Let people write to your application by email.

The examples keep letters that readers send to `letters@example.org`. Your mail server or mail service passes each message on to your application, which saves it and answers at once. The worker reads it afterwards.

## Install it {#install}

It needs [jobs](/guides/jobs). Your application has them if there’s a `cmd/worker`.

```bash
grail generate install mailbox
grail generate model Letter sender:string subject:string body:text
grail db:migrate
```

Incoming messages wait in a table of their own. `Letter` is yours.

## Take the messages in {#relay}

Add this to the public routes in `web/routes.go`.

```go
public.Handle("/inbound", mailbox.Relay{
	DB: db, Password: os.Getenv("RELAY_PASSWORD"), MaxBytes: 13 << 20,
})
```

Messages come as a POST over HTTPS, with the user name `actionmailbox` and the password. Use a long random one. `MaxBytes` covers the whole message with its attachments. In your [own HTTP server](/guides/production), allow as much and give it the time that takes.

The answer is 204 when the message is saved and a job waits for it. If the sender never gets that answer and tries again, the same message is saved only once.

## Connect your mail server {#connect}

Anything that can post the original message works. Many mail services have a setting for it, often called “raw MIME”. If yours sends fields in a form instead, write a small handler that checks its [signature](/guides/services#webhooks) and passes the original message to `mailbox.Receive`.

With a mail server of your own, let it run this command and give it the message.

```bash
curl --fail --silent --show-error --config /etc/blog-relay --header "Content-Type: message/rfc822" --data-binary @- https://blog.example.org/inbound
```

The file `/etc/blog-relay` has one line, `user = "actionmailbox:…"`, with the password. Only the mail server may read it. In Postfix, you set such a command up as a [pipe](https://www.postfix.org/pipe.8.html). If it fails, the server has to keep the message and try again.

## Read them {#read}

The worker calls a function of yours with each message. Save it as `domain/receive_mail.go`.

```go
package domain

import (
	"context"
	"mime"
	"net/mail"

	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/record"
)

func ReceiveMail(ctx context.Context, tx record.Tx, msg *mail.Message) error {
	to, err := mailbox.Recipients(msg.Header)
	if err != nil {
		return err
	}
	switch {
	case to.Contains("letters@example.org"):
		return receiveLetter(ctx, tx, msg)
	default:
		return mailbox.ErrBounce
	}
}

func receiveLetter(ctx context.Context, tx record.Tx, msg *mail.Message) error {
	from, err := mail.ParseAddress(msg.Header.Get("From"))
	if err != nil {
		return mailbox.ErrBounce
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		return mailbox.ErrBounce
	}
	limits := mailbox.MIME{MaxParts: 20, MaxBytes: 8 << 20, MaxBodyBytes: 12 << 20}
	parts, err := limits.Decode(msg)
	if err != nil {
		return err
	}
	for _, part := range parts {
		if part.Kind == "text/plain" && part.Name == "" {
			_, err = Letters.Create(ctx, tx,
				Letters.Sender.Set(from.Address), Letters.Subject.Set(subject), Letters.Body.Set(string(part.Data)))
			return err
		}
	}
	return mailbox.ErrBounce // There was nothing to read.
}
```

Use one `case` for each address. Save everything with `tx`, so that a message is either handled completely or not at all.

| You return | What happens |
| --- | --- |
| `nil` | The message is done. |
| `mailbox.ErrBounce` | It’s set aside as unwanted, without an answer. |
| Any other error | Your changes are undone, and it’s tried again. After five attempts it counts as failed. |

Start it in `queues`, in `cmd/worker/queues.go`.

```go
inbox, err := mailbox.Router{}.Poll(db, domain.ReceiveMail)
if err != nil {
	return runtime, err
}
runtime.Worker.Queues = append(runtime.Worker.Queues, inbox)
```

Keep the function quick. To call another server, or to send mail, queue a job with `tx`.

## Don’t trust the sender {#trust}

Anyone can write any name into `From`. It tells you who a message claims to be from. That’s fine for a letter that you read yourself, but not for acting as one of your users.

To let people post by email, give each of them a secret address, such as `post+4fk2…@example.org`, and look up the user by it. Use a [signed token](/guides/security) or a random one in a column. It’s a password, so let them replace it.

The rest is a stranger’s too:

- Show the text like any other, with `{{ }}`. Don’t put an HTML part on a page.
- A file’s name and type are only what the sender says. Check them as for [an upload](/guides/files).
- The recipients include everyone on the message, also blind ones. Only use them to choose what to do.

## Keep the attachments {#attachments}

`Decode` gives you every part of the message. A part with a `Name` is a file, with its bytes in `Data`. [Store it](/guides/files) under a name of your own and keep the sender’s name in a column.

Set the limits, as in the example. Without them, `Decode` accepts only 64 KiB, and a letter with a photo is refused even if you don’t want the photo. Files grow by a third when they’re mailed, so `MaxBodyBytes` has to be larger than `MaxBytes`. The relay’s own `MaxBytes` covers the whole message, so it has to be a little larger again.

## Answer {#answer}

Queue a job that [sends the mail](/guides/email). To keep the conversation together in the reader’s mail program, set the parent of your message with `WithParent(msg.Header)`, and pass on what it gives you in the job. Mark it as an automatic answer with `AutoReply`, so that two programs don’t write to each other for ever.

To tell somebody that their message couldn’t be taken, return `mailbox.BounceWith(queue, value)`. It queues a job of yours instead of the changes. It doesn’t answer messages that say they came from a machine.

## Look after the inbox {#inbox}

Each message stays in the table with everything in it, so that a second copy is recognized. Delete the old ones, and with them other people’s private mail. Add this to `queues` too.

```go
runtime.Worker.Queues = append(runtime.Worker.Queues, job.MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
	const batch = 500
	n, err := mailbox.PurgeBatch(ctx, db, time.Now().AddDate(0, 0, -30), batch)
	return n, n == batch, err
}))
```

Messages that failed wait for you, until this deletes them as well. Find them, and when you’ve fixed the cause, give their IDs to `mailbox.Retry`.

```sql
SELECT id, processed_at FROM grail_mailbox_inbound_emails WHERE status = 'failed';
```

On PostgreSQL, the table is `grail_mailbox.inbound_emails`.

## Test it {#test}

`mailbox.Receive` takes the message as text, and the router handles one at a time.

```go
func TestReceiveMail(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	const letter = "From: Ada <ada@example.org>\r\nTo: letters@example.org\r\n" +
		"Subject: =?utf-8?q?Two_herons_=E2=80=A6?=\r\n\r\nThey’re back."
	for _, message := range []string{letter, letter, "From: ben@example.org\r\nTo: nobody@example.org\r\n\r\nHello?"} {
		if _, err := mailbox.Receive(ctx, db, []byte(message)); err != nil {
			t.Fatal(err)
		}
	}
	for {
		worked, err := mailbox.Router{}.ProcessOne(ctx, db, domain.ReceiveMail)
		if err != nil {
			t.Fatal(err)
		}
		if !worked {
			break
		}
	}
	letters, err := domain.Letters.All(ctx, db)
	if err != nil || len(letters) != 1 {
		t.Fatal(letters, err)
	}
	if got := letters[0]; *got.Sender != "ada@example.org" || *got.Subject != "Two herons …" || *got.Body != "They’re back." {
		t.Error(*got.Sender, *got.Subject, *got.Body)
	}
}
```

To try the whole way on your own computer, save a message from your mail program as a file and post it with the command above. Over plain HTTP, the address doesn’t exist, so you need HTTPS there too.
