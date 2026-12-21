package signed

import (
	"bytes"
	"crypto"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
)

// Active Support's key_generator_test.rb vectors.
func TestKeyGeneratorVectors(t *testing.T) {
	const want = "c92322ad55ee691520e8e0f279b53e7a5cc9c1f8efca98295ae252b04cc6e2274c3aaf75ef53b260a6dc548f3e5fbb8af0edf10e7663cf7054c35bcc12835fc0"
	secret := bytes.Repeat([]byte("0"), 64)
	g, err := NewKeyGenerator(secret, KeyOptions{Digest: crypto.SHA256, Iterations: 65536})
	if err != nil {
		t.Fatal(err)
	}
	clear(secret)
	for _, size := range []int{64, 32} {
		got, err := g.GenerateKey("some_salt", size)
		if err != nil || hex.EncodeToString(got) != want[:size*2] {
			t.Fatal(size, err)
		}
	}
}

func TestKeyGeneratorCache(t *testing.T) {
	secret := bytes.Repeat([]byte("X"), 64)
	g, err := NewKeyGenerator(secret, KeyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprintf("%v %#v %+v", g, g, &g), "XXX") {
		t.Fatal("secret in output")
	}
	want, err := DeriveKey(secret, "13")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			copyOfGenerator := g
			got, err := copyOfGenerator.GenerateKey("13", 32)
			if err != nil || !bytes.Equal(got, want) {
				t.Error("unexpected key", err)
			}
			clear(got)
		})
	}
	wg.Wait()
	for _, req := range []keyRequest{{"13", 37}, {"1", 337}, {"13|37", 64}, {"1", 32}, {"13", 32}} {
		got, err := g.GenerateKey(req.salt, req.size)
		if err != nil || len(got) != req.size || bytes.Equal(got[:32], want) != (req.salt == "13") {
			t.Fatal(req, err)
		}
	}
}

func TestInvalidKeyGenerator(t *testing.T) {
	secret := make([]byte, 32)
	for _, o := range []KeyOptions{{Digest: crypto.SHA1}, {Digest: crypto.MD5}, {Iterations: -1}} {
		if _, err := NewKeyGenerator(secret, o); err == nil {
			t.Fatal(o)
		}
	}
	g, _ := NewKeyGenerator(secret, KeyOptions{})
	for _, req := range []keyRequest{{"salt", -1}, {"salt", 0}, {"", 32}} {
		if _, err := g.GenerateKey(req.salt, req.size); err == nil {
			t.Fatal(req)
		}
	}
	if _, err := (KeyGenerator{}).GenerateKey("salt", 32); err == nil {
		t.Fatal("zero generator")
	}
}

func TestLiveRailsDigestRotation(t *testing.T) {
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	secret := bytes.Repeat([]byte("x"), 64)
	old, err := NewKeyGenerator(secret, KeyOptions{Digest: crypto.SHA512})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := old.GenerateKey("notices", 32)
	if err != nil {
		t.Fatal(err)
	}
	current, err := DeriveKey(secret, "notices")
	if err != nil {
		t.Fatal(err)
	}
	both, err := NewEncryptor[string]("notice", prior, current)
	if err != nil {
		t.Fatal(err)
	}
	token, err := both.Encrypt("from Go", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+lib, "-ractive_support", "-ractive_support/key_generator", "-ractive_support/message_encryptor", "-e", `
ActiveSupport::Messages::Metadata.use_message_serializer_for_metadata = true
def encryptor(digest)
  generator = ActiveSupport::KeyGenerator.new("x"*64, iterations: 1000, hash_digest_class: digest)
  ActiveSupport::MessageEncryptor.new(generator.generate_key("notices", 32), cipher: "aes-256-gcm", serializer: JSON)
end
current = encryptor(OpenSSL::Digest::SHA256)
abort "invalid current key" unless current.decrypt_and_verify(STDIN.read, purpose: "notice") == "from Go"
puts encryptor(OpenSSL::Digest::SHA512).encrypt_and_sign("from Rails", purpose: "notice")
`)
	cmd.Stdin = strings.NewReader(token)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	previous := strings.TrimSpace(string(out))
	if got, decryptErr := both.Decrypt(previous); decryptErr != nil || got != "from Rails" {
		t.Fatal(got, decryptErr)
	}
	retired, err := NewEncryptor[string]("notice", current)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := retired.Decrypt(previous); !errtree.Exact(err, ErrInvalid) {
		t.Fatal("accepted retired key", err)
	}
}

// Ruby OpenSSL::PKCS5.pbkdf2_hmac with 1000 iterations and 32 output bytes.
func TestAdditionalDigests(t *testing.T) {
	for digest, want := range map[crypto.Hash]string{
		crypto.SHA224:     "228bfc60b650b6759b97f12aaf3da9f4557095a670006565e1a5a55bbc9db01f",
		crypto.SHA384:     "16ca9512e1be3afa5007346cc3bf6bef9927664fe55280501223f946f77e0d32",
		crypto.SHA512:     "877de08f66815920663fd9fd5523426f77d126afb086d3e2373f66aecd5f7b60",
		crypto.SHA512_224: "f9e985a1c52b48f23e03f6eecfcc1d93b894ed66c74bc0de3de7c135bf5b6994",
		crypto.SHA512_256: "be6d0d7ab34468c4f89cfc76f0ee62fb9608dff840f93043146674272d747636",
	} {
		g, err := NewKeyGenerator(bytes.Repeat([]byte("0"), 64), KeyOptions{Digest: digest})
		if err != nil {
			t.Fatal(err)
		}
		got, err := g.GenerateKey("some_salt", 32)
		if err != nil || hex.EncodeToString(got) != want {
			t.Fatal(digest, err)
		}
	}
}

// Rails.application.message_verifier calls generate_key(salt) without
// the explicit length used by the AES-256-GCM encryptor.
func TestRailsVerifierKeyLength(t *testing.T) {
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	cmd := testcases.Ruby(t.Context(), "-I"+lib, "-ractive_support", "-ractive_support/key_generator", "-ractive_support/message_verifier", "-ractive_support/message_verifiers", "-rjson", "-e", `
ActiveSupport::Messages::Metadata.use_message_serializer_for_metadata = true
generator = ActiveSupport::KeyGenerator.new("x"*64, iterations: 1000, hash_digest_class: OpenSSL::Digest::SHA256)
verifiers = ActiveSupport::MessageVerifiers.new { |salt| generator.generate_key(salt) }.rotate(serializer: JSON, digest: "SHA256")
puts verifiers["notices"].generate("from Rails", purpose: "notice")
`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	g, err := NewKeyGenerator(bytes.Repeat([]byte("x"), 64), KeyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{32, 64} {
		key, err := g.GenerateKey("notices", size)
		if err != nil {
			t.Fatal(err)
		}
		v, err := NewVerifier[string]("notice", SigningKey{Secret: key, Digest: crypto.SHA256})
		if err != nil {
			t.Fatal(err)
		}
		got, err := v.Verify(strings.TrimSpace(string(out)))
		if size == 32 && !errtree.Exact(err, ErrInvalid) || size == 64 && (err != nil || got != "from Rails") {
			t.Fatal(size, got, err)
		}
	}
}

func TestDerivedVerifier(t *testing.T) {
	keys, err := NewKeyGenerator(bytes.Repeat([]byte("a"), 32), KeyOptions{Digest: crypto.SHA512})
	if err != nil {
		t.Fatal(err)
	}
	key, err := keys.GenerateKey("streams", 32)
	if err != nil {
		t.Fatal(err)
	}
	old, err := New[int64]("messages", key)
	if err != nil {
		t.Fatal(err)
	}
	token, err := old.SignURL(42, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	v, err := keys.Verifier[int64]("streams", "messages")
	if err != nil {
		t.Fatal(err)
	}
	if value, err := v.Verify(token); err != nil || value != 42 {
		t.Fatalf("verify = %d, %v", value, err)
	}
	if _, err := keys.Verifier[int64]("", "messages"); err == nil {
		t.Fatal("accepted empty salt")
	}
}
