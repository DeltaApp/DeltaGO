// Package nsfw is the HTTP client for the private image moderation service.
package nsfw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

const maxResponseBytes = 1 << 20

// Result is the normalized response returned by the NudeNet service.
type Result struct {
	Filename         string      `json:"filename,omitempty"`
	NSFW             bool        `json:"nsfw"`
	Decision         string      `json:"decision"`
	Threshold        float64     `json:"threshold"`
	MaxExplicitScore float64     `json:"max_explicit_score"`
	Detections       []Detection `json:"detections"`
	Note             string      `json:"note,omitempty"`
}

// Detection describes a detected body-part class.
type Detection struct {
	Class string    `json:"class"`
	Score float64   `json:"score"`
	Box   []float64 `json:"box,omitempty"`
}

// Client calls the scanner over the private application network.
type Client struct {
	baseURL string
	http    *http.Client
}

// New creates a scanner client. An empty URL disables scanning.
func New(baseURL string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    &http.Client{Timeout: timeout},
	}
}

// Enabled reports whether a scanner endpoint has been configured.
func (c *Client) Enabled() bool { return c != nil && c.baseURL != "" }

// Scan sends image bytes as multipart/form-data to the scanner.
func (c *Client) Scan(ctx context.Context, filename, contentType string, image []byte) (*Result, error) {
	if !c.Enabled() {
		return nil, errors.New("NSFW scanner is not configured")
	}
	if len(image) == 0 {
		return nil, errors.New("empty image")
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, safeFilename(filename)))
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	part, err := writer.CreatePart(header)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(image); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	endpoint := c.baseURL + "/detect"
	if _, err := url.ParseRequestURI(endpoint); err != nil {
		return nil, fmt.Errorf("invalid scanner endpoint: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling NSFW scanner: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("NSFW scanner returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxResponseBytes {
		return nil, errors.New("NSFW scanner response is too large")
	}
	var result Result
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("invalid NSFW scanner response: %w", err)
	}
	if result.Decision != "allow" && result.Decision != "block" {
		return nil, errors.New("NSFW scanner returned an unknown decision")
	}
	return &result, nil
}

func safeFilename(s string) string {
	s = strings.ReplaceAll(s, `"`, "_")
	s = strings.ReplaceAll(s, "\r", "_")
	s = strings.ReplaceAll(s, "\n", "_")
	if s == "" {
		return "upload"
	}
	if len(s) > 128 {
		return s[:128]
	}
	return s
}
