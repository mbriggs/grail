package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record/sqlite"
)

// Mirror reconciles shared originals with a private S3-compatible bucket.
// Reserve the inventory/ prefix exclusively for this shop. Supply a signing
// transport and a deadline. Run periodically, including after Sweep.
// A late PUT after a lost reply may require another pass.
func (p Photos) Mirror(ctx context.Context, transport http.RoundTripper, bucket string) error {
	if transport == nil {
		return errors.New("missing photo mirror transport")
	}
	m := photoMirror{transport, strings.TrimRight(bucket, "/")}
	remote, err := m.keys(ctx)
	if err != nil {
		return err
	}
	f := inventory.ProductPhotos
	keys, err := sqlite.Pluck(ctx, p.DB, f.BlobKey.SelectFrom(f.Distinct()))
	if err != nil {
		return err
	}
	for _, key := range keys {
		if !photoDir.MatchString(key) {
			return errInvalidPhoto
		}
		if !remote[key] {
			if err := p.copyOriginal(ctx, m, key); err != nil {
				return err
			}
		}
		delete(remote, key)
	}
	for key := range remote {
		if err := p.removeSwept(ctx, m, key); err != nil {
			return err
		}
	}
	return nil
}

// An unattached original can be linked again until Sweep removes its
// directory. Once gone, neither Attach nor a late browser PUT can revive it.
func (p Photos) removeSwept(ctx context.Context, m photoMirror, key string) error {
	if _, err := p.Files.Stat(key); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return m.change(ctx, http.MethodDelete, key, nil)
}

func (p Photos) copyOriginal(ctx context.Context, m photoMirror, key string) error {
	data, err := p.Files.ReadFile(key + "/original")
	if err != nil {
		return err
	}
	if err := m.change(ctx, http.MethodPut, key, data); err != nil {
		return err
	}
	// Sweep can complete while the PUT is in flight.
	return p.removeSwept(ctx, m, key)
}

type photoMirror struct {
	transport http.RoundTripper
	bucket    string
}

const mirrorPrefix = "inventory/"

func (m photoMirror) change(ctx context.Context, method, key string, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, method, m.bucket+"/"+mirrorPrefix+key, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if method == http.MethodPut {
		sum := sha256.Sum256(data)
		req.Header.Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
		req.Header.Set("If-None-Match", "*")
	}
	resp, err := m.transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if method == http.MethodPut && resp.StatusCode == http.StatusPreconditionFailed {
		return nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("photo mirror %s: HTTP %d", method, resp.StatusCode)
	}
	return nil
}

type mirrorPage struct {
	XMLName xml.Name `xml:"ListBucketResult"`
	Keys    []string `xml:"Contents>Key"`
	More    bool     `xml:"IsTruncated"`
	Next    string   `xml:"NextContinuationToken"`
}

func (m photoMirror) page(ctx context.Context, token string) (mirrorPage, error) {
	q := url.Values{"list-type": {"2"}, "prefix": {mirrorPrefix}}
	if token != "" {
		q.Set("continuation-token", token)
	}
	var page mirrorPage
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.bucket+"?"+q.Encode(), nil)
	if err != nil {
		return page, err
	}
	resp, err := m.transport.RoundTrip(req)
	if err != nil {
		return page, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("photo mirror list: HTTP %d", resp.StatusCode)
	}
	return page, xml.NewDecoder(resp.Body).Decode(&page)
}

func (m photoMirror) keys(ctx context.Context) (map[string]bool, error) {
	keys := make(map[string]bool)
	seen := map[string]bool{"": true}
	for token := ""; ; {
		page, err := m.page(ctx, token)
		if err != nil {
			return nil, err
		}
		for _, name := range page.Keys {
			if key, ok := strings.CutPrefix(name, mirrorPrefix); ok && photoDir.MatchString(key) {
				keys[key] = true
			}
		}
		if !page.More {
			return keys, nil
		}
		if seen[page.Next] {
			return nil, errors.New("invalid photo mirror continuation")
		}
		token = page.Next
		seen[token] = true
	}
}
