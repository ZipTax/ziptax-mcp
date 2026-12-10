package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// ZipTaxClient handles HTTP communication with the ZipTax REST API.
type ZipTaxClient struct {
	baseURL    string
	httpClient *http.Client
}

// NewZipTaxClient creates a new ZipTax API client.
func NewZipTaxClient(baseURL string) *ZipTaxClient {
	return &ZipTaxClient{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
}

// apiKeyHeader is the request header the ZipTax API reads the API key
// from. The key never goes in the request URL: net/http's *url.Error
// quotes the full URL, query included, so a transport failure would hand
// the key back to the MCP client in the tool error, and every proxy and
// access log on the way would record it.
const apiKeyHeader = "X-API-KEY"

// get sends a GET request for u with apiKey in the X-API-KEY header.
func (c *ZipTaxClient) get(apiKey string, u *url.URL) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(apiKeyHeader, apiKey)
	return c.httpClient.Do(req)
}

// LookupTax calls the ZipTax API tax lookup endpoint. The apiKey is sent
// in the X-API-KEY header, never in the URL.
func (c *ZipTaxClient) LookupTax(apiKey, version string, params map[string]string) (json.RawMessage, error) {
	u, err := url.Parse(fmt.Sprintf("%s/request/%s", c.baseURL, version))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}

	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()

	resp, err := c.get(apiKey, u)
	if err != nil {
		return nil, fmt.Errorf("API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	return json.RawMessage(body), nil
}

// GetAccountMetrics calls the ZipTax account metrics endpoint. The apiKey
// is sent in the X-API-KEY header, never in the URL.
func (c *ZipTaxClient) GetAccountMetrics(apiKey, version string) (json.RawMessage, error) {
	u, err := url.Parse(fmt.Sprintf("%s/account/%s/metrics", c.baseURL, version))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}

	resp, err := c.get(apiKey, u)
	if err != nil {
		return nil, fmt.Errorf("API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	return json.RawMessage(body), nil
}
