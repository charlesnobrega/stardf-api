package github

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const githubAPIURL = "https://api.github.com"

type IssueClient struct {
	token  string
	owner  string
	repo   string
	client *http.Client
}

func NewIssueClient() *IssueClient {
	return &IssueClient{
		token:  os.Getenv("GITHUB_TOKEN"),
		owner:  os.Getenv("GITHUB_REPO_OWNER"),
		repo:   os.Getenv("GITHUB_REPO_NAME"),
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *IssueClient) IsConfigured() bool {
	return strings.TrimSpace(c.token) != "" &&
		strings.TrimSpace(c.owner) != "" &&
		strings.TrimSpace(c.repo) != ""
}

type CreateIssueRequest struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Labels []string `json:"labels"`
}

func (c *IssueClient) CreateIssue(title, body string, labels []string) (string, error) {
	if !c.IsConfigured() {
		return "", fmt.Errorf("github not configured")
	}

	payload := CreateIssueRequest{
		Title:  title,
		Body:   body,
		Labels: labels,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	url := fmt.Sprintf("%s/repos/%s/%s/issues", githubAPIURL, c.owner, c.repo)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "stardf-api/1.0")

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var result struct {
		HTMLURL string `json:"html_url"`
		Number  int    `json:"number"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("github API returned %d", resp.StatusCode)
	}
	return result.HTMLURL, nil
}
