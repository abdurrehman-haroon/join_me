package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"joinme/backend/internal/database"
)

// roundTrip answers Resend's API in place of the network.
type roundTrip func(*http.Request) *http.Response

func (answer roundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return answer(request), nil
}

func TestResendSender(t *testing.T) {
	var sent map[string]any
	accepted := roundTrip(func(request *http.Request) *http.Response {
		if request.URL.String() != "https://api.resend.com/emails" || request.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("request: %s %v", request.URL, request.Header)
		}
		json.NewDecoder(request.Body).Decode(&sent)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"1"}`))}
	})
	sender := ResendSender{APIKey: "test-key", From: "Join Me <onboarding@resend.dev>", Client: &http.Client{Transport: accepted}}
	if err := sender.SendCode(context.Background(), "a@example.test", "123456", database.EmailCodePurposeVerifyEmail); err != nil {
		t.Fatal(err)
	}
	if sent["from"] != "Join Me <onboarding@resend.dev>" || !strings.Contains(sent["subject"].(string), "123456") ||
		!strings.Contains(sent["text"].(string), "123456") {
		t.Fatalf("sent: %v", sent)
	}

	// A refusal carries Resend's reason, so the log says why the email did not go.
	refused := roundTrip(func(*http.Request) *http.Response {
		return &http.Response{StatusCode: 403, Status: "403 Forbidden",
			Body: io.NopCloser(strings.NewReader(`{"message":"You can only send testing emails to your own email address"}`))}
	})
	sender.Client = &http.Client{Transport: refused}
	err := sender.SendCode(context.Background(), "b@example.test", "123456", database.EmailCodePurposeResetPassword)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "only send testing emails") {
		t.Fatalf("refusal: %v", err)
	}
}
