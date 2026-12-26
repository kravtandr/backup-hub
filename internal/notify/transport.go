// Package notify delivers individual notifications without scheduling retries.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

type Client struct {
	HTTP *http.Client
}

// DeliveryError contains only safe, machine-readable delivery information.
type DeliveryError struct {
	Code       string
	Temporary  bool
	RetryAfter time.Duration
}

func (e *DeliveryError) Error() string { return e.Code }

const (
	timeout = 10 * time.Second
	maxBody = 64 << 10
)

var (
	direct       = &http.Transport{IdleConnTimeout: 90 * time.Second}
	tokenPattern = regexp.MustCompile(`^[a-zA-Z0-9_:-]+$`)
	chatPattern  = regexp.MustCompile(`^-?[0-9]+$`)
)

// Send posts a plain text message to a numeric Telegram chat.
func (c Client) Send(ctx context.Context, token, chatID, text string) error {
	if !tokenPattern.MatchString(token) || !chatPattern.MatchString(chatID) || text == "" {
		return &DeliveryError{Code: "INVALID_MESSAGE"}
	}
	body, err := json.Marshal(map[string]string{"chat_id": chatID, "text": text})
	if err != nil {
		return &DeliveryError{Code: "INVALID_MESSAGE"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.telegram.org/bot"+token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return &DeliveryError{Code: "INVALID_MESSAGE"}
	}
	req.Header.Set("Content-Type", "application/json")
	return c.deliver(req, true)
}

// Signal sends a bodyless GET to a trusted HTTPS monitoring endpoint.
func (c Client) Signal(ctx context.Context, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return &DeliveryError{Code: "INVALID_ENDPOINT"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &DeliveryError{Code: "INVALID_ENDPOINT"}
	}
	return c.deliver(req, false)
}

func (c Client) deliver(req *http.Request, telegram bool) error {
	client := http.Client{}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	if client.Transport == nil {
		client.Transport = direct
	}
	if client.Timeout <= 0 || client.Timeout > timeout {
		client.Timeout = timeout
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := client.Do(req)
	if err != nil {
		return networkError(err)
	}
	defer resp.Body.Close()

	status := resp.StatusCode
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	var reply struct {
		OK         *bool `json:"ok"`
		Code       int   `json:"error_code"`
		Parameters struct {
			Retry int64 `json:"retry_after"`
		} `json:"parameters"`
	}
	valid := telegram && err == nil && len(data) <= maxBody && json.Unmarshal(data, &reply) == nil
	delay := retryHeader(resp.Header.Get("Retry-After"))
	if valid && seconds(reply.Parameters.Retry) > delay {
		delay = seconds(reply.Parameters.Retry)
	}
	if status < 200 || status >= 300 {
		return rejection(status, delay)
	}
	if err != nil {
		return networkError(err)
	}
	if len(data) > maxBody {
		return &DeliveryError{Code: "RESPONSE_TOO_LARGE"}
	}
	if telegram {
		if !valid || reply.OK == nil {
			return &DeliveryError{Code: "INVALID_RESPONSE"}
		}
		if !*reply.OK {
			return rejection(reply.Code, delay)
		}
	}
	return nil
}

func networkError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return &DeliveryError{Code: "CANCELED"}
	case errors.Is(err, context.DeadlineExceeded):
		return &DeliveryError{Code: "TIMEOUT", Temporary: true}
	default:
		return &DeliveryError{Code: "NETWORK", Temporary: true}
	}
}

func rejection(status int, delay time.Duration) error {
	switch {
	case status == 429:
		return &DeliveryError{Code: "RATE_LIMITED", Temporary: true, RetryAfter: delay}
	case status == 408 || status == 425 || status >= 500 && status < 600:
		return &DeliveryError{Code: "UNAVAILABLE", Temporary: true, RetryAfter: delay}
	case status >= 300 && status < 400:
		return &DeliveryError{Code: "REDIRECT"}
	default:
		return &DeliveryError{Code: "REJECTED"}
	}
}

func retryHeader(value string) time.Duration {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return seconds(n)
	}
	if t, err := http.ParseTime(value); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func seconds(n int64) time.Duration {
	if n <= 0 || n > int64((1<<63-1)/time.Second) {
		return 0
	}
	return time.Duration(n) * time.Second
}
