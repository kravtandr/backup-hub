package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func checkError(t *testing.T, err error, want DeliveryError) {
	t.Helper()
	got, ok := err.(*DeliveryError)
	if !ok || *got != want || got.Error() != want.Code || errors.Unwrap(err) != nil {
		t.Fatalf("got %#v, want %+v", err, want)
	}
}

func TestSend(t *testing.T) {
	const message = "*plain* <b>тест</b>\n&"
	for _, chat := range []string{"-100123", "123"} {
		calls := 0
		c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			defer r.Body.Close()
			if r.Method != "POST" || r.URL.String() != "https://api.telegram.org/bot123:test/sendMessage" || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("unexpected Telegram request")
			}
			if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > timeout {
				t.Fatal("missing timeout")
			}
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body, map[string]any{"text": message, "chat_id": chat}) {
				t.Fatal("unexpected payload")
			}
			return response(200, `{"ok":true,"result":{}}`), nil
		})}}
		if err := c.Send(context.Background(), "123:test", chat, message); err != nil || calls != 1 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
}

func TestSendErrors(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		body, header string
		want         DeliveryError
	}{
		{"api rejection", 200, `{"ok":false,"description":"private"}`, "", DeliveryError{Code: "REJECTED"}},
		{"api unavailable", 200, `{"ok":false,"error_code":502}`, "", DeliveryError{"UNAVAILABLE", true, 0}},
		{"api limit", 200, `{"ok":false,"error_code":429,"parameters":{"retry_after":12}}`, "", DeliveryError{"RATE_LIMITED", true, 12 * time.Second}},
		{"limit", 429, `{"ok":false,"parameters":{"retry_after":15}}`, "10", DeliveryError{"RATE_LIMITED", true, 15 * time.Second}},
		{"header", 429, "private", "42", DeliveryError{"RATE_LIMITED", true, 42 * time.Second}},
		{"overflow", 429, "", "9223372036854775807", DeliveryError{"RATE_LIMITED", true, 0}},
		{"forbidden", 403, "private", "", DeliveryError{Code: "REJECTED"}},
		{"server", 503, `{"ok":true}`, "3", DeliveryError{"UNAVAILABLE", true, 3 * time.Second}},
		{"missing ok", 200, `{}`, "", DeliveryError{Code: "INVALID_RESPONSE"}},
		{"bad json", 200, `{"ok":true} private`, "", DeliveryError{Code: "INVALID_RESPONSE"}},
		{"large", 200, strings.Repeat("x", maxBody+1), "", DeliveryError{Code: "RESPONSE_TOO_LARGE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				r.Body.Close()
				resp := response(tc.status, tc.body)
				resp.Header.Set("Retry-After", tc.header)
				return resp, nil
			})}}
			checkError(t, c.Send(context.Background(), "123:private", "-1", "private"), tc.want)
			if calls != 1 {
				t.Fatal("unexpected retry")
			}
		})
	}
}

const endpoint = "https://example.invalid/private?key=private"

func TestSignalAndValidation(t *testing.T) {
	calls := 0
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.Body != nil || r.URL.String() != endpoint {
			t.Fatal("unexpected signal")
		}
		return response(204, ""), nil
	})}}
	ctx := context.Background()
	for _, bad := range []string{"http://example.invalid", "https://user:private@example.invalid", "https://@example.invalid", "https:///path", "https://:443", "https://%xx", "relative"} {
		checkError(t, c.Signal(ctx, bad), DeliveryError{Code: "INVALID_ENDPOINT"})
	}
	for _, chat := range []string{"@name", "1.2", "-", ""} {
		checkError(t, c.Send(ctx, "123:private", chat, "private"), DeliveryError{Code: "INVALID_MESSAGE"})
	}
	checkError(t, c.Send(ctx, "bad?private", "-1", "private"), DeliveryError{Code: "INVALID_MESSAGE"})
	if err := c.Signal(ctx, endpoint); err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestRedirects(t *testing.T) {
	calls := 0
	original := errors.New("original redirect policy")
	h := &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
		return original
	}, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Body != nil {
			r.Body.Close()
		}
		resp := response(307, "private")
		resp.Header.Set("Location", "https://other.invalid/private")
		return resp, nil
	})}
	c := Client{HTTP: h}
	want := DeliveryError{Code: "REDIRECT"}
	checkError(t, c.Send(context.Background(), "123:private", "1", "private"), want)
	checkError(t, c.Signal(context.Background(), endpoint), want)
	if calls != 2 || h.Timeout != time.Minute || h.CheckRedirect == nil || h.CheckRedirect(nil, nil) != original {
		t.Fatal("redirect followed or client mutated")
	}
}

func TestCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return nil, r.Context().Err()
	})}}
	checkError(t, c.Signal(ctx, endpoint), DeliveryError{Code: "CANCELED"})
}

func TestNetworkRedaction(t *testing.T) {
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, errors.New("private transport details")
	})}}
	want := DeliveryError{"NETWORK", true, 0}
	checkError(t, c.Send(context.Background(), "123:private", "1", "private"), want)
	checkError(t, c.Signal(context.Background(), endpoint), want)
}

func TestTimeout(t *testing.T) {
	c := Client{HTTP: &http.Client{Timeout: 20 * time.Millisecond, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}}
	checkError(t, c.Signal(context.Background(), endpoint), DeliveryError{"TIMEOUT", true, 0})
}
