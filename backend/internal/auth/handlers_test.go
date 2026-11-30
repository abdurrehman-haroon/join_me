package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"joinme/backend/internal/database"
	"joinme/backend/migrations"
)

// capturedCodes stands in for email: it remembers the last code sent to each address.
type capturedCodes struct {
	mu    sync.Mutex
	codes map[string]string
}

func (sender *capturedCodes) SendCode(_ context.Context, email, code string, purpose database.EmailCodePurpose) error {
	sender.mu.Lock()
	defer sender.mu.Unlock()
	sender.codes[string(purpose)+" "+email] = code
	return nil
}

func (sender *capturedCodes) last(purpose database.EmailCodePurpose, email string) string {
	sender.mu.Lock()
	defer sender.mu.Unlock()
	return sender.codes[string(purpose)+" "+email]
}

func TestHelpers(t *testing.T) {
	for raw, want := range map[string]string{
		"  Ali.Awan@Example.COM ": "ali.awan@example.com",
		"a@b.co":                  "a@b.co",
	} {
		if got, ok := normalizeEmail(raw); !ok || got != want {
			t.Fatalf("%q: %q %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"", "no-at.example.com", "@example.com", "a@localhost", "a@b@c.com", "a b@c.com", "a@.com", "a@com."} {
		if _, ok := normalizeEmail(raw); ok {
			t.Fatalf("accepted %q", raw)
		}
	}
	for email, want := range map[string]string{
		"ali.awan3032@gmail.com": "Ali Awan",
		"sara_k+games@lums.edu":  "Sara K",
		"12345@example.com":      "Player",
	} {
		if got := nameFromEmail(email); got != want {
			t.Fatalf("%s: %q want %q", email, got, want)
		}
	}
	if code, ok := normalizeCode(" 123 456 "); !ok || code != "123456" {
		t.Fatalf("code with spaces: %q %v", code, ok)
	}
	for _, password := range []string{"short", "          ", strings.Repeat("x", maxPasswordLength+1)} {
		if passwordProblem(password) == "" {
			t.Fatalf("accepted password %q", password)
		}
	}
	hash, err := hashPassword("correct horse battery")
	if err != nil || !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("hash %q (%v)", hash, err)
	}
	other, _ := hashPassword("correct horse battery")
	if hash == other {
		t.Fatal("two hashes of one password share a salt")
	}
	if !passwordMatches("correct horse battery", hash) || passwordMatches("correct horse batter", hash) || passwordMatches("x", "garbage") {
		t.Fatal("password check")
	}
}

func TestSignInFlow(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("auth_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}

	queries := database.New(pool)
	sender := &capturedCodes{codes: map[string]string{}}
	// Stand-in for Google: the "token" is "<subject>|<email>|<verified>".
	fakeProvider := func(_ context.Context, idToken string) (ProviderAccount, error) {
		parts := strings.Split(idToken, "|")
		if len(parts) != 3 {
			return ProviderAccount{}, fmt.Errorf("bad token")
		}
		return ProviderAccount{Subject: parts[0], Email: parts[1], EmailVerified: parts[2] == "true", Name: "Google Name"}, nil
	}
	handler := Handler{Queries: queries, Pool: pool, Sender: sender, Secret: []byte("test secret"),
		VerifyGoogle: fakeProvider, VerifyApple: fakeProvider}
	whoAmI := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		fmt.Fprint(w, UserID(request.Context()).String())
	})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/signup", handler.Signup)
	mux.HandleFunc("POST /auth/verify-email/code", handler.ResendVerification)
	mux.HandleFunc("POST /auth/verify-email", handler.VerifyEmail)
	mux.HandleFunc("POST /auth/login", handler.Login)
	mux.HandleFunc("POST /auth/password-reset/code", handler.RequestPasswordReset)
	mux.HandleFunc("POST /auth/password-reset", handler.ResetPassword)
	mux.HandleFunc("POST /auth/google", handler.SignInWithGoogle)
	mux.HandleFunc("POST /auth/apple", handler.SignInWithApple)
	mux.HandleFunc("POST /auth/logout", handler.Logout)
	mux.Handle("GET /me", Require(queries, whoAmI))
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}
	type session struct {
		Token     string `json:"token"`
		IsNewUser bool   `json:"is_new_user"`
		User      struct {
			ID          string  `json:"id"`
			DisplayName string  `json:"display_name"`
			Username    *string `json:"username"`
			Email       *string `json:"email"`
		} `json:"user"`
	}
	expect := func(method, path, body string, want int) session {
		t.Helper()
		response := call(method, path, body, "")
		if response.Code != want {
			t.Fatalf("%s %s %s: %d want %d: %s", method, path, body, response.Code, want, response.Body.String())
		}
		var result session
		if want == 200 {
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Token == "" {
				t.Fatalf("session body %s (%v)", response.Body.String(), err)
			}
		}
		return result
	}
	whoIs := func(token string) (int, string) {
		response := call("GET", "/me", "", token)
		return response.Code, response.Body.String()
	}
	wrong := func(code string) string {
		if code == "000000" {
			return "000001"
		}
		return "000000"
	}
	// The timestamp trigger keeps created_at fixed; this isolated schema switches it off
	// so the test can pretend earlier codes were sent a while ago.
	if _, err = pool.Exec(ctx, "ALTER TABLE email_codes DISABLE TRIGGER manage_timestamps"); err != nil {
		t.Fatal(err)
	}
	age := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, "UPDATE email_codes SET created_at = created_at - interval '1 minute'"); err != nil {
			t.Fatal(err)
		}
	}
	verifyEmail := database.EmailCodePurposeVerifyEmail
	resetPassword := database.EmailCodePurposeResetPassword

	// Without a session, protected routes refuse.
	if code, _ := whoIs(""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := whoIs("not-a-real-token"); code != 401 {
		t.Fatalf("unknown token: %d", code)
	}

	// Sign-up checks its input, then emails a code; only an HMAC of the code is stored.
	expect("POST", "/auth/signup", `{"email":"not an email","password":"long enough pw","username":"ali"}`, 400)
	expect("POST", "/auth/signup", `{"email":"ali@example.com","password":"short","username":"ali"}`, 400)
	expect("POST", "/auth/signup", `{"email":"ali@example.com","password":"long enough pw","username":"a b"}`, 400)
	expect("POST", "/auth/signup", `{"email":" Ali@Example.com ","password":"first password","username":" Ali_Awan "}`, 202)
	email := "ali@example.com"
	code := sender.last(verifyEmail, email)
	var stored []byte
	var passwordHash string
	if err = pool.QueryRow(ctx, "SELECT code_hash FROM email_codes WHERE email=$1", email).Scan(&stored); err != nil || len(code) != 6 || strings.Contains(string(stored), code) {
		t.Fatalf("stored code: %q (%v)", code, err)
	}
	if err = pool.QueryRow(ctx, "SELECT password_hash FROM users WHERE email=$1", email).Scan(&passwordHash); err != nil || strings.Contains(passwordHash, "first password") {
		t.Fatalf("stored password: %v", err)
	}

	// Someone else signing up with the same unverified email changes nothing but sends a
	// new code to the inbox; the newest code counts.
	age()
	expect("POST", "/auth/signup", `{"email":"ali@example.com","password":"stranger password","username":"stranger"}`, 202)
	if sender.last(verifyEmail, email) == code {
		t.Fatal("no new code")
	}
	expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":%q,"code":%q,"password":"second password"}`, email, code), 401)
	code = sender.last(verifyEmail, email)

	// An unverified account cannot sign in; a right password gets a 403 and a code.
	expect("POST", "/auth/login", `{"login":"ali@example.com","password":"stranger password"}`, 401)
	expect("POST", "/auth/login", `{"login":"ali@example.com","password":"first password"}`, 403)

	// Verifying sets the password sent with the code and signs the device in; a code works once.
	expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":%q,"code":%q,"password":"short"}`, email, code), 400)
	expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":%q,"code":%q,"password":"second password"}`, email, wrong(code)), 401)
	first := expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":%q,"code":"%s %s","password":"second password"}`, email, code[:3], code[3:]), 200)
	if !first.IsNewUser || first.User.DisplayName != "Ali_Awan" || first.User.Username == nil || *first.User.Username != "Ali_Awan" ||
		first.User.Email == nil || *first.User.Email != email {
		t.Fatalf("verified: %+v", first)
	}
	expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":%q,"code":%q,"password":"second password"}`, email, code), 401)
	expect("POST", "/auth/login", `{"login":"ali@example.com","password":"first password"}`, 401)
	if status, id := whoIs(first.Token); status != 200 || id != first.User.ID {
		t.Fatalf("signed in: %d %s", status, id)
	}
	expect("POST", "/auth/signup", `{"email":"ali@example.com","password":"third password","username":"ali.again"}`, 409)

	// Password sign-in: wrong password, unknown email and right password.
	expect("POST", "/auth/login", `{"login":"ali@example.com","password":"wrong password"}`, 401)
	expect("POST", "/auth/login", `{"login":"nobody@example.com","password":"second password"}`, 401)
	second := expect("POST", "/auth/login", `{"login":"ALI@example.com","password":"second password"}`, 200)
	if second.IsNewUser || second.User.ID != first.User.ID || second.Token == first.Token {
		t.Fatalf("second sign-in: %+v", second)
	}

	// The username works for sign-in too, ignoring case, and is unique ignoring case.
	if byName := expect("POST", "/auth/login", `{"login":"ali_awan","password":"second password"}`, 200); byName.User.ID != first.User.ID {
		t.Fatalf("username sign-in: %+v", byName)
	}
	expect("POST", "/auth/login", `{"login":"ali_awan","password":"wrong password"}`, 401)
	expect("POST", "/auth/login", `{"login":"no_such_user","password":"second password"}`, 401)
	expect("POST", "/auth/signup", `{"email":"other@example.com","password":"other password","username":"ALI_AWAN"}`, 409)

	// An unverified account signing in by username is told which email to verify.
	expect("POST", "/auth/signup", `{"email":"hamza@example.com","password":"hamza password","username":"hamza"}`, 202)
	unverified := call("POST", "/auth/login", `{"login":"Hamza","password":"hamza password"}`, "")
	var needsCode struct {
		Email string `json:"email"`
	}
	if unverified.Code != 403 || json.Unmarshal(unverified.Body.Bytes(), &needsCode) != nil || needsCode.Email != "hamza@example.com" {
		t.Fatalf("unverified username sign-in: %d %s", unverified.Code, unverified.Body.String())
	}

	// Signing out ends only that device's session.
	if response := call("POST", "/auth/logout", "", first.Token); response.Code != 204 {
		t.Fatalf("logout: %d", response.Code)
	}
	if status, _ := whoIs(first.Token); status != 401 {
		t.Fatalf("after logout: %d", status)
	}
	if status, _ := whoIs(second.Token); status != 200 {
		t.Fatalf("other device after logout: %d", status)
	}

	// Password reset: unknown emails get the same answer and no email; a verification
	// code cannot reset a password; a reset signs every other device out.
	expect("POST", "/auth/password-reset/code", `{"email":"nobody@example.com"}`, 204)
	if sender.last(resetPassword, "nobody@example.com") != "" {
		t.Fatal("reset code sent to an unknown email")
	}
	age()
	expect("POST", "/auth/verify-email/code", `{"email":"ali@example.com"}`, 204)
	if sender.last(verifyEmail, email) != code {
		t.Fatal("verification code resent to a verified account")
	}
	expect("POST", "/auth/password-reset/code", `{"email":"ali@example.com"}`, 204)
	resetCode := sender.last(resetPassword, email)
	expect("POST", "/auth/password-reset", fmt.Sprintf(`{"email":%q,"code":%q,"password":"short"}`, email, resetCode), 400)
	expect("POST", "/auth/password-reset", fmt.Sprintf(`{"email":%q,"code":%q,"password":"new password!"}`, email, wrong(resetCode)), 401)
	reset := expect("POST", "/auth/password-reset", fmt.Sprintf(`{"email":%q,"code":%q,"password":"new password!"}`, email, resetCode), 200)
	if status, _ := whoIs(second.Token); status != 401 {
		t.Fatalf("old device after reset: %d", status)
	}
	if status, _ := whoIs(reset.Token); status != 200 {
		t.Fatalf("device that reset: %d", status)
	}
	expect("POST", "/auth/login", `{"login":"ali@example.com","password":"second password"}`, 401)
	expect("POST", "/auth/login", `{"login":"ali@example.com","password":"new password!"}`, 200)

	// Expired sessions are refused.
	if _, err = pool.Exec(ctx, "UPDATE sessions SET expires_at = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	if status, _ := whoIs(reset.Token); status != 401 {
		t.Fatalf("expired session: %d", status)
	}

	// Five wrong tries lock a code, even if the right one comes next. Expired codes fail.
	expect("POST", "/auth/signup", `{"email":"sara@example.com","password":"sara password","username":"sara"}`, 202)
	code = sender.last(verifyEmail, "sara@example.com")
	for range maxFailedAttempts {
		expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":"sara@example.com","code":%q,"password":"sara password"}`, wrong(code)), 401)
	}
	expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":"sara@example.com","code":%q,"password":"sara password"}`, code), 429)
	age()
	expect("POST", "/auth/verify-email/code", `{"email":"sara@example.com"}`, 204)
	code = sender.last(verifyEmail, "sara@example.com")
	if _, err = pool.Exec(ctx, "UPDATE email_codes SET expires_at = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	expect("POST", "/auth/verify-email", fmt.Sprintf(`{"email":"sara@example.com","code":%q,"password":"sara password"}`, code), 401)

	// One code per 30 seconds, and at most five per email per hour. Sign-up reports the
	// limit; resend answers 204 regardless, so it cannot reveal unverified accounts.
	if _, err = pool.Exec(ctx, "DELETE FROM email_codes"); err != nil {
		t.Fatal(err)
	}
	saraSignup := `{"email":"sara@example.com","password":"sara password","username":"sara"}`
	expect("POST", "/auth/signup", saraSignup, 202)
	expect("POST", "/auth/signup", saraSignup, 429)
	expect("POST", "/auth/verify-email/code", `{"email":"sara@example.com"}`, 204)
	for attempt := 1; attempt <= maxCodesPerHour; attempt++ {
		want := 202
		if attempt == maxCodesPerHour {
			want = 429
		}
		age()
		expect("POST", "/auth/signup", saraSignup, want)
	}
	var saraCodes int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM email_codes WHERE email='sara@example.com'").Scan(&saraCodes); err != nil || saraCodes != maxCodesPerHour {
		t.Fatalf("codes after limits: %d (%v)", saraCodes, err)
	}

	// Google: the first sign-in creates a verified account; the next finds it.
	expect("POST", "/auth/google", `{"id_token":"garbage"}`, 401)
	expect("POST", "/auth/google", `{"id_token":"g-1|zara@example.com|false"}`, 401)
	google := expect("POST", "/auth/google", `{"id_token":"g-1|Zara@Example.com|true"}`, 200)
	if !google.IsNewUser || google.User.DisplayName != "Google Name" || google.User.Email == nil || *google.User.Email != "zara@example.com" ||
		google.User.Username == nil || *google.User.Username != "zara" {
		t.Fatalf("google sign-up: %+v", google)
	}
	zara2 := expect("POST", "/auth/google", `{"id_token":"g-9|zara@elsewhere.com|true"}`, 200)
	if zara2.User.Username == nil || *zara2.User.Username != "zara2" {
		t.Fatalf("second zara: %+v", zara2)
	}
	again := expect("POST", "/auth/google", `{"id_token":"g-1|zara@example.com|true"}`, 200)
	if again.IsNewUser || again.User.ID != google.User.ID {
		t.Fatalf("google again: %+v", again)
	}
	// A Google-only account has no password to sign in with.
	expect("POST", "/auth/login", `{"login":"zara@example.com","password":"any password"}`, 401)

	// Google links to the existing account with the same verified email.
	linked := expect("POST", "/auth/google", `{"id_token":"g-2|ali@example.com|true"}`, 200)
	if linked.IsNewUser || linked.User.ID != first.User.ID {
		t.Fatalf("google link: %+v", linked)
	}
	expect("POST", "/auth/login", `{"login":"ali@example.com","password":"new password!"}`, 200)

	// Someone who signed up with Sara's email never verified it; when Sara arrives through
	// Google her account is verified and that person's password stops working.
	saraGoogle := expect("POST", "/auth/google", `{"id_token":"g-3|sara@example.com|true"}`, 200)
	if saraGoogle.IsNewUser {
		t.Fatalf("sara: %+v", saraGoogle)
	}
	expect("POST", "/auth/login", `{"login":"sara@example.com","password":"sara password"}`, 401)

	// Apple accounts can hide their email; the app passes the name Apple gave it.
	apple := expect("POST", "/auth/apple", `{"identity_token":"a-1||false","display_name":"Noor"}`, 200)
	if !apple.IsNewUser || apple.User.Email != nil || apple.User.DisplayName != "Noor" || apple.User.Username == nil || *apple.User.Username != "noor" {
		t.Fatalf("apple: %+v", apple)
	}
	if again := expect("POST", "/auth/apple", `{"identity_token":"a-1||false"}`, 200); again.User.ID != apple.User.ID {
		t.Fatalf("apple again: %+v", again)
	}

	// Ten wrong passwords pause sign-in for that email, even with the right password.
	// Switching between email and username does not get around the limit.
	for attempt := range maxFailedLogins {
		login := "ali@example.com"
		if attempt%2 == 1 {
			login = "Ali_Awan"
		}
		expect("POST", "/auth/login", fmt.Sprintf(`{"login":%q,"password":"guess guess guess"}`, login), 401)
	}
	expect("POST", "/auth/login", `{"login":"ali_awan","password":"new password!"}`, 429)

	// A provider without configuration is refused.
	unconfigured := Handler{Queries: queries, Pool: pool, Sender: sender, Secret: []byte("test secret")}
	response := httptest.NewRecorder()
	unconfigured.SignInWithGoogle(response, httptest.NewRequest("POST", "/auth/google", strings.NewReader(`{"id_token":"g-1|zara@example.com|true"}`)))
	if response.Code != 503 {
		t.Fatalf("unconfigured google: %d", response.Code)
	}
}
