package research

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

const (
	MaxBytes         = 256 << 10
	MaxResponseBytes = 4 << 20
	MaxDocumentBytes = 32 << 20
	Timeout          = 20 * time.Second
	MaxRedirects     = 5
)

var (
	ErrURL         = errors.New("source requires an explicit HTTPS URL without credentials")
	ErrDestination = errors.New("source destination is not public")
	ErrRedirects   = errors.New("source redirect limit exceeded")
	ErrHTTPStatus  = errors.New("source returned an unsuccessful or partial HTTP response")
	ErrMediaType   = errors.New("source media type is unsupported")
	ErrEncoding    = errors.New("source encoding is unsupported")
	ErrTooLarge    = errors.New("source document is too large")
	ErrMarkup      = errors.New("source HTML cannot be read as Markdown; read it raw")
)

type Options struct {
	Markup      bool
	Publication bool
}

type Result struct {
	RequestedURL string       `json:"requested_url"`
	FinalURL     string       `json:"final_url,omitempty"`
	FetchedAt    time.Time    `json:"fetched_at"`
	StatusCode   int          `json:"status_code,omitempty"`
	ContentType  string       `json:"content_type,omitempty"`
	Text         string       `json:"text"`
	SHA256       string       `json:"sha256"`
	Complete     bool         `json:"complete"`
	Truncated    bool         `json:"truncated"`
	Document     []byte       `json:"-"`
	Publication  *Publication `json:"publication,omitempty"`
}

func (r *Result) Extracted(text string) {
	r.Text = text
	sum := sha256.Sum256([]byte(text))
	r.SHA256 = hex.EncodeToString(sum[:])
}

type Reader struct {
	transport *http.Transport
}

func New() *Reader {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &Reader{transport: &http.Transport{
		Proxy:                  nil,
		DialContext:            dialPublic,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  10 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		Protocols:              protocols,
	}}
}

func (r *Reader) Fetch(ctx context.Context, rawURL string, options Options) (result Result, err error) {
	result.RequestedURL = rawURL
	defer func() {
		result.FetchedAt = time.Now().UTC()
		sum := sha256.Sum256([]byte(result.Text))
		result.SHA256 = hex.EncodeToString(sum[:])
	}()
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	transport := r.transport.Clone()
	dial := transport.DialContext
	transport.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
		return dial(ctx, network, address)
	}
	defer transport.CloseIdleConnections()
	if err = ctx.Err(); err != nil {
		return result, err
	}
	target, err := parseURL(rawURL)
	if err != nil {
		return result, err
	}
	for redirects := 0; ; redirects++ {
		request, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if requestErr != nil {
			return result, fmt.Errorf("%w: %v", ErrURL, requestErr)
		}
		request.Header.Set("Accept", "text/*, application/json, application/*+json, application/xml, application/xhtml+xml, application/*;q=0.9, image/*;q=0.8")
		request.Header.Set("Accept-Encoding", "identity")
		request.Header.Set("User-Agent", "Biv Core-source-reader")
		response, requestErr := transport.RoundTrip(request)
		if requestErr != nil {
			if ctx.Err() != nil {
				requestErr = ctx.Err()
			}
			return result, fmt.Errorf("fetch source: %w", requestErr)
		}
		result.FinalURL = target.String()
		result.StatusCode = response.StatusCode
		result.ContentType = response.Header.Get("Content-Type")
		switch response.StatusCode {
		case 301, 302, 303, 307, 308:
			if err := response.Body.Close(); err != nil {
				return result, fmt.Errorf("close redirect response: %w", err)
			}
			if redirects == MaxRedirects {
				return result, ErrRedirects
			}
			location := response.Header.Get("Location")
			if location == "" {
				return result, fmt.Errorf("%w: redirect has no Location", ErrURL)
			}
			next, locationErr := target.Parse(location)
			if locationErr != nil {
				return result, fmt.Errorf("%w: invalid redirect Location", ErrURL)
			}
			target, err = parseURL(next.String())
			if err != nil {
				return result, fmt.Errorf("source redirect: %w", err)
			}
			continue
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 ||
			response.StatusCode == http.StatusPartialContent || response.Header.Get("Content-Range") != "" {
			return result, errors.Join(fmt.Errorf("%w: HTTP %d", ErrHTTPStatus, response.StatusCode), response.Body.Close())
		}
		err = errors.Join(readText(response, &result, options), response.Body.Close())
		if err != nil {
			result.Complete = false
		}
		if ctx.Err() != nil {
			result.Complete = false
			return result, ctx.Err()
		}
		return result, err
	}
}
