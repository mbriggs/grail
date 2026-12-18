package webpush

import "testing"

func TestVAPIDKeys(t *testing.T) {
	const contact = "mailto:ops@example.org"
	public, private, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, padding := range []string{"", "="} {
		key, err := ParsePublicKey(public + padding)
		if err != nil || key != public {
			t.Fatal("public key did not round trip")
		}
		sender, err := New(private+padding, contact)
		if err != nil || sender.PublicKey() != key {
			t.Fatal("generated pair does not match")
		}
	}
	for _, bad := range []string{"", public[:80], private, public + "==", public + "\n", public + "!"} {
		if _, err := ParsePublicKey(bad); err == nil {
			t.Fatal("invalid application server key accepted")
		}
	}
	for _, bad := range []string{private + "==", private + "\n", public} {
		if _, err := New(bad, contact); err == nil {
			t.Fatal("invalid signing key accepted")
		}
	}
}
