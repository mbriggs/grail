package accounts

import (
	"encoding/hex"
	"time"

	"github.com/mbriggs/grail/signed"
)

// MailLinks is disabled when the installation has no account mail service.
type MailLinks struct {
	resets      *signed.Encryptor[resetRequest]
	invitations *signed.Encryptor[verification]
}

const resetLifetime = 15 * time.Minute
const verificationLifetime = 24 * time.Hour

func NewMailLinks(secret string) (MailLinks, error) {
	if secret == "" {
		return MailLinks{}, nil
	}
	key, err := hex.DecodeString(secret)
	if err != nil {
		return MailLinks{}, signed.ErrEncryptionKey
	}
	// Changing the lifetime also invalidates previously issued reset links.
	passwords, err := signed.NewEncryptor[resetRequest]("password-reset/"+resetLifetime.String(), key)
	if err != nil {
		return MailLinks{}, err
	}
	invites, err := signed.NewEncryptor[verification]("join-email", key)
	if err != nil {
		return MailLinks{}, err
	}
	return MailLinks{passwords, invites}, nil
}

func (m MailLinks) Enabled() bool { return m.invitations != nil }
