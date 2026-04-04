package scraper

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// StarDFClient calls the StarDF-Anime web API running locally or remotely.
// For the mobile app, this proxies requests to the Go scraper engine.
type StarDFClient struct {
	baseURL    string
	httpClient *http.Client
}

func NewStarDFClient(baseURL string) *StarDFClient {
	return &StarDFClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

type SearchResult struct {
	Name          string         `json:"Name"`
	NameRomaji    string         `json:"NameRomaji,omitempty"`
	NameEnglish   string         `json:"NameEnglish,omitempty"`
	NameNative    string         `json:"NameNative,omitempty"`
	ImageURL      string         `json:"ImageURL"`
	TotalEpisodes int            `json:"TotalEpisodes"`
	MediaType     string         `json:"MediaType"`
	AniListID     int            `json:"AniListID,omitempty"`
	Sources       []SourceDetail `json:"Sources"`
}

type SourceDetail struct {
	Name      string `json:"Name"`
	URL       string `json:"URL"`
	AnimeName string `json:"AnimeName,omitempty"`
}

type Episode struct {
	Number string `json:"Number"`
	Num    int    `json:"Num"`
	URL    string `json:"URL"`
	Title  struct {
		English string `json:"English"`
	} `json:"Title"`
}

type StreamResult struct {
	URL      string            `json:"url"`
	Metadata map[string]string `json:"metadata"`
}

func (c *StarDFClient) Search(query, mediaType string) ([]SearchResult, error) {
	u := fmt.Sprintf("%s/api/search?q=%s&type=%s",
		c.baseURL,
		url.QueryEscape(query),
		url.QueryEscape(mediaType),
	)
	resp, err := c.httpClient.Get(u)
	if err != nil {
		return nil, fmt.Errorf("search request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search returned %d", resp.StatusCode)
	}

	var results []SearchResult
	if err := json.NewDecoder(resp.Body).Decode(&results); err != nil {
		return nil, err
	}
	return results, nil
}

func (c *StarDFClient) GetEpisodes(sourceURL, sourceName string) ([]Episode, error) {
	u := fmt.Sprintf("%s/api/episodes?url=%s&source=%s",
		c.baseURL,
		url.QueryEscape(sourceURL),
		url.QueryEscape(sourceName),
	)
	resp, err := c.httpClient.Get(u)
	if err != nil {
		return nil, fmt.Errorf("episodes request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("episodes returned %d: %s", resp.StatusCode, string(body))
	}

	var payload struct {
		Episodes []Episode `json:"episodes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Episodes, nil
}

func (c *StarDFClient) GetStream(episodeURL, sourceName string) (*StreamResult, error) {
	u := fmt.Sprintf("%s/api/stream?url=%s&source=%s",
		c.baseURL,
		url.QueryEscape(episodeURL),
		url.QueryEscape(sourceName),
	)
	resp, err := c.httpClient.Get(u)
	if err != nil {
		return nil, fmt.Errorf("stream request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("stream returned %d: %s", resp.StatusCode, string(body))
	}

	var result StreamResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	return &result, nil
}
