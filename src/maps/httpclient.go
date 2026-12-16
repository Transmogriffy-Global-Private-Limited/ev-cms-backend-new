package maps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// maxResponseBytes caps what an adapter reads from a provider response.
const maxResponseBytes = 1 << 20

// HTTPClient is the one HTTP path every real adapter uses. It applies the
// MAPS_REQUEST_TIMEOUT, caps the response size and maps failures onto the
// package errors. Its errors never carry the URL (a key may sit in the query
// string), headers or bodies: only the error kind and the HTTP status.
type HTTPClient struct {
	http *http.Client
}

// NewHTTPClient returns a client whose every request ends after timeout.
func NewHTTPClient(timeout time.Duration) *HTTPClient {
	return &HTTPClient{http: &http.Client{Timeout: timeout}}
}

// PostJSON sends body as JSON and decodes a 2xx JSON answer into out.
func (client *HTTPClient) PostJSON(ctx context.Context, url string, header http.Header, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("%w: encode request", ErrRejected)
	}
	return client.do(ctx, http.MethodPost, url, header, payload, out)
}

// GetJSON decodes a 2xx JSON answer of a GET into out.
func (client *HTTPClient) GetJSON(ctx context.Context, url string, header http.Header, out any) error {
	return client.do(ctx, http.MethodGet, url, header, nil, out)
}

func (client *HTTPClient) do(ctx context.Context, method, url string, header http.Header, payload []byte, out any) error {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return fmt.Errorf("%w: build request", ErrRejected)
	}
	for name, values := range header {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.http.Do(request)
	if err != nil {
		return transportError(err)
	}
	defer response.Body.Close()
	if err := statusError(response.StatusCode); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
		return err
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return transportError(err)
	}
	if len(body) > maxResponseBytes {
		return fmt.Errorf("%w: response too large", ErrUnavailable)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("%w: unreadable response", ErrUnavailable)
		}
	}
	return nil
}

// transportError hides the *url.Error text (it contains the URL).
func transportError(err error) error {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Errorf("%w: timeout", ErrUnavailable)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%w: cancelled", ErrUnavailable)
	default:
		return fmt.Errorf("%w: connection failed", ErrUnavailable)
	}
}

// statusError maps an HTTP status onto the package errors; nil for 2xx.
func statusError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("%w (HTTP %d)", ErrKey, status)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("%w (HTTP %d)", ErrQuota, status)
	case status >= 500:
		return fmt.Errorf("%w (HTTP %d)", ErrUnavailable, status)
	default:
		return fmt.Errorf("%w (HTTP %d)", ErrRejected, status)
	}
}
