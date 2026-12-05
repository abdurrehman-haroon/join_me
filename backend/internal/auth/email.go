package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"joinme/backend/internal/database"
)

// Sender delivers a 6-digit code to an email address.
type Sender interface {
	SendCode(ctx context.Context, email, code string, purpose database.EmailCodePurpose) error
}

// LogSender prints codes to the server log instead of emailing them. For development only:
// anyone who can read the log can verify any address.
type LogSender struct{}

func (LogSender) SendCode(_ context.Context, email, code string, purpose database.EmailCodePurpose) error {
	log.Printf("%s code for %s: %s", purpose, email, code)
	return nil
}

// ResendSender emails codes through the Resend API (https://resend.com).
type ResendSender struct {
	APIKey string
	From   string
	Client *http.Client
}

func (sender ResendSender) SendCode(ctx context.Context, email, code string, purpose database.EmailCodePurpose) error {
	subject := fmt.Sprintf("%s is your Join Me verification code", code)
	text := fmt.Sprintf("Welcome to Join Me. Your verification code is %s.\n\n"+
		"It expires in 10 minutes. If you didn't sign up, you can ignore this email.", code)
	if purpose == database.EmailCodePurposeResetPassword {
		subject = fmt.Sprintf("%s is your Join Me password reset code", code)
		text = fmt.Sprintf("Your Join Me password reset code is %s.\n\n"+
			"It expires in 10 minutes. If you didn't ask to reset your password, you can ignore this email; "+
			"your password has not changed.", code)
	}
	body, err := json.Marshal(map[string]any{
		"from":    sender.From,
		"to":      []string{email},
		"subject": subject,
		"text":    text,
	})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+sender.APIKey)
	request.Header.Set("Content-Type", "application/json")
	client := sender.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		// Resend explains refusals (an unverified sender, a test sender writing to someone
		// else) in the body; it holds no secrets.
		reason, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return fmt.Errorf("resend returned %s: %s", response.Status, bytes.TrimSpace(reason))
	}
	return nil
}
