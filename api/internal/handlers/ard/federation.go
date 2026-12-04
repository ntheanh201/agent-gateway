package ard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Federation modes of POST /search.
const (
	federationAuto      = "auto"
	federationReferrals = "referrals"
	federationNone      = "none"
)

const (
	upstreamTimeout  = 2 * time.Second
	upstreamMaxBytes = 1 << 20
	upstreamPageSize = 100
)

type referral struct {
	Identifier  string `json:"identifier"`
	DisplayName string `json:"displayName"`
	Type        string `json:"type"`
	URL         string `json:"url"` // already a complete search endpoint
}

// referrals describes the configured upstream registries.
func (h *Handler) referrals() []referral {
	out := []referral{}
	for _, search := range h.Config.ARDUpstreamRegistries {
		u, err := url.Parse(search)
		if err != nil {
			continue
		}
		out = append(out, referral{
			Identifier:  "urn:air:" + u.Hostname() + ":registry:" + slugify(u.Port()+" "+u.Path),
			DisplayName: u.Host,
			Type:        RegistryMediaType,
			URL:         search,
		})
	}
	return out
}

// queryUpstreams asks every upstream registry at once. A registry that fails or
// takes longer than upstreamTimeout contributes nothing. Results keep the
// configured registry order and name their registry in source.
func (h *Handler) queryUpstreams(ctx context.Context, query json.RawMessage) []searchResult {
	upstreams := h.Config.ARDUpstreamRegistries
	// federation "none" stops registries that point at each other from looping.
	body, err := json.Marshal(map[string]any{
		"query":      query,
		"federation": federationNone,
		"pageSize":   upstreamPageSize,
	})
	if err != nil {
		return nil
	}
	found := make([][]searchResult, len(upstreams))
	var wg sync.WaitGroup
	for i, search := range upstreams {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results, err := queryUpstream(ctx, search, body)
			if err != nil {
				if h.Log != nil {
					h.Log.Warn("ard upstream search failed", "registry", search, "error", err)
				}
				return
			}
			found[i] = results
		}()
	}
	wg.Wait()
	var out []searchResult
	for _, results := range found {
		out = append(out, results...)
	}
	return out
}

func queryUpstream(ctx context.Context, search string, body []byte) ([]searchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, search, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var out struct {
		Results []searchResult `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, upstreamMaxBytes)).Decode(&out); err != nil {
		return nil, err
	}
	if len(out.Results) > upstreamPageSize {
		out.Results = out.Results[:upstreamPageSize]
	}
	kept := out.Results[:0]
	for _, r := range out.Results {
		if r.Identifier == "" {
			continue
		}
		r.Score = min(max(r.Score, 0), 100)
		r.Source = search
		kept = append(kept, r)
	}
	return kept, nil
}
