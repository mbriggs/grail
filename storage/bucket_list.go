package storage

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type bucketPage struct {
	XMLName xml.Name `xml:"ListBucketResult"`
	Next    string   `xml:"NextContinuationToken"`
	Keys    []string `xml:"Contents>Key"`
	More    bool     `xml:"IsTruncated"`
}

// Keys lists owned keys relative to Prefix. Use a deadline. Any failed or
// truncated listing returns no keys, so cleanup cannot use a partial result.
func (b Bucket) Keys(ctx context.Context) (map[string]bool, error) {
	keys := make(map[string]bool)
	seen := map[string]bool{"": true}
	const maxListingPages = 100_000
	token := ""
	for range maxListingPages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := b.page(ctx, token)
		if err != nil {
			return nil, err
		}
		for _, name := range page.Keys {
			if key, ok := strings.CutPrefix(name, b.Prefix); ok && b.Owns(key) {
				keys[key] = true
			}
		}
		if !page.More {
			return keys, nil
		}
		if seen[page.Next] {
			return nil, errors.New("storage: invalid bucket continuation")
		}
		seen[page.Next] = true
		token = page.Next
	}
	return nil, errors.New("storage: bucket listing page limit exceeded")
}

func (b Bucket) page(ctx context.Context, token string) (page bucketPage, err error) {
	base, err := b.base(ctx)
	if err != nil {
		return page, err
	}
	q := url.Values{"list-type": {"2"}, "prefix": {b.Prefix}}
	if token != "" {
		q.Set("continuation-token", token)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+q.Encode(), nil)
	if err != nil {
		return page, err
	}
	res, err := b.Transport.RoundTrip(req)
	if err != nil {
		return page, err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	if res.StatusCode != http.StatusOK {
		return page, fmt.Errorf("storage: bucket list returned HTTP %d", res.StatusCode)
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return page, err
	}
	if len(data) > limit {
		return page, errors.New("storage: oversized bucket listing")
	}
	if err = xml.Unmarshal(data, &page); err != nil {
		return page, err
	}
	return page, nil
}
