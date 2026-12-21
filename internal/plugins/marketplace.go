package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// maxMarketplaceIndexBytes caps the size of a fetched marketplace index JSON.
const maxMarketplaceIndexBytes = 10 << 20

// SearchMarketplaces returns plugins matching the query across marketplaces.
func (s *Store) SearchMarketplaces(ctx context.Context, query, marketplaceName string) ([]SearchResult, error) {
	marketplaces, err := s.LoadMarketplaces()
	if err != nil {
		return nil, err
	}
	if len(marketplaces) == 0 {
		return nil, fmt.Errorf("no marketplaces configured")
	}

	query = strings.ToLower(query)
	var results []SearchResult
	var fetchErrs []error
	matchedMarketplace := false
	for _, marketplace := range marketplaces {
		if marketplaceName != "" && marketplace.Name != marketplaceName {
			continue
		}
		if marketplaceName != "" {
			matchedMarketplace = true
		}

		index, err := fetchMarketplaceIndex(ctx, marketplace)
		if err != nil {
			fetchErrs = append(fetchErrs, err)
			continue
		}

		for _, plugin := range index.Plugins {
			name := strings.ToLower(plugin.Name)
			desc := strings.ToLower(plugin.Description)
			if query == "" || strings.Contains(name, query) || strings.Contains(desc, query) {
				results = append(results, SearchResult{Marketplace: marketplace, Plugin: plugin})
			}
		}
	}

	if marketplaceName != "" && !matchedMarketplace {
		return nil, fmt.Errorf("marketplace %q not configured", marketplaceName)
	}
	if len(results) == 0 {
		if len(fetchErrs) > 0 {
			return nil, fmt.Errorf("no plugins matched %q; marketplace errors: %w", query, errors.Join(fetchErrs...))
		}
		if marketplaceName != "" {
			return nil, fmt.Errorf("no matches in marketplace %q", marketplaceName)
		}
		return nil, fmt.Errorf("no plugins matched %q", query)
	}
	if len(fetchErrs) > 0 {
		return results, fmt.Errorf("some marketplaces could not be searched: %w", errors.Join(fetchErrs...))
	}
	return results, nil
}

// ResolveMarketplacePlugin finds a plugin entry by name.
func (s *Store) ResolveMarketplacePlugin(ctx context.Context, name, marketplaceName string) (Marketplace, MarketplacePlugin, error) {
	if err := ValidateName(name); err != nil {
		return Marketplace{}, MarketplacePlugin{}, err
	}

	marketplaces, err := s.LoadMarketplaces()
	if err != nil {
		return Marketplace{}, MarketplacePlugin{}, err
	}
	if len(marketplaces) == 0 {
		return Marketplace{}, MarketplacePlugin{}, fmt.Errorf("no marketplaces configured")
	}

	matchedMarketplace := false
	for _, marketplace := range marketplaces {
		if marketplaceName != "" && marketplace.Name != marketplaceName {
			continue
		}
		if marketplaceName != "" {
			matchedMarketplace = true
		}

		index, err := fetchMarketplaceIndex(ctx, marketplace)
		if err != nil {
			return Marketplace{}, MarketplacePlugin{}, fmt.Errorf("cannot resolve plugin %q while marketplace %q is unavailable: %w", name, marketplace.Name, err)
		}

		for _, plugin := range index.Plugins {
			if plugin.Name == name {
				if plugin.Type != "" && plugin.Type != TypeExecutable && plugin.Type != TypeWasm {
					return Marketplace{}, MarketplacePlugin{}, fmt.Errorf("plugin %q in marketplace %q has invalid type %q", name, marketplace.Name, plugin.Type)
				}
				if isHTTPURL(marketplace.URL) && !isHTTPURL(plugin.URL) {
					return Marketplace{}, MarketplacePlugin{}, fmt.Errorf("plugin %q in remote marketplace %q must use an http:// or https:// url", name, marketplace.Name)
				}
				return marketplace, plugin, nil
			}
		}
	}

	if marketplaceName != "" && !matchedMarketplace {
		return Marketplace{}, MarketplacePlugin{}, fmt.Errorf("marketplace %q not configured", marketplaceName)
	}
	if marketplaceName != "" {
		return Marketplace{}, MarketplacePlugin{}, fmt.Errorf("plugin %q not found in marketplace %q", name, marketplaceName)
	}
	return Marketplace{}, MarketplacePlugin{}, fmt.Errorf("plugin %q not found in marketplaces", name)
}

func fetchMarketplaceIndex(ctx context.Context, marketplace Marketplace) (MarketplaceIndex, error) {
	source := marketplace.URL
	var reader io.Reader

	if isHTTPURL(source) {
		client := &http.Client{Timeout: 10 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return MarketplaceIndex{}, fmt.Errorf("marketplace %q: %w", marketplace.Name, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return MarketplaceIndex{}, fmt.Errorf("marketplace %q: %w", marketplace.Name, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return MarketplaceIndex{}, fmt.Errorf("marketplace %q: unexpected status %s", marketplace.Name, resp.Status)
		}
		reader = resp.Body
	} else {
		path, err := localPath(source)
		if err != nil {
			return MarketplaceIndex{}, fmt.Errorf("marketplace %q: %w", marketplace.Name, err)
		}
		file, err := openRegularFile(path)
		if err != nil {
			return MarketplaceIndex{}, fmt.Errorf("marketplace %q: %w", marketplace.Name, err)
		}
		defer func() { _ = file.Close() }()
		reader = file
	}

	data, err := io.ReadAll(io.LimitReader(reader, maxMarketplaceIndexBytes+1))
	if err != nil {
		return MarketplaceIndex{}, fmt.Errorf("marketplace %q: %w", marketplace.Name, err)
	}
	if int64(len(data)) > maxMarketplaceIndexBytes {
		return MarketplaceIndex{}, fmt.Errorf("marketplace %q: index exceeds maximum size of %d bytes", marketplace.Name, maxMarketplaceIndexBytes)
	}

	var index MarketplaceIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return MarketplaceIndex{}, fmt.Errorf("marketplace %q: %w", marketplace.Name, err)
	}
	return index, nil
}
