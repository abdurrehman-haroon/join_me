package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"joinme/backend/internal/database"
)

const (
	codeLifetime    = 10 * time.Minute
	sessionLifetime = 90 * 24 * time.Hour
	// Wrong guesses allowed per code before it stops working.
	maxFailedAttempts = 5
	// Codes allowed per email and purpose per hour, and the wait between two codes.
	maxCodesPerHour = 5
	resendWait      = 30 * time.Second
	// Passwords are counted in characters; the upper limit only stops absurd inputs.
	minPasswordLength = 10
	maxPasswordLength = 200
)

type Handler struct {
	Queries *database.Queries
	Pool    *pgxpool.Pool
	Sender  Sender
	// Secret keys the HMAC of stored codes, so a database copy cannot be used to guess them.
	Secret []byte
	// Check Google and Apple ID tokens. Nil when that provider is not configured.
	VerifyGoogle ProviderVerifier
	VerifyApple  ProviderVerifier
}

// Signup creates an account with an unverified email and emails a code to verify it.
// Signing up again before verifying changes nothing but sends a new code: the password
// is set by whoever verifies with the emailed code, so a stranger who signs up with
// someone else's address cannot choose the password that ends up on the account.
func (handler Handler) Signup(w http.ResponseWriter, request *http.Request) {
	var input struct {
		Email    string `json:"email"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	email, ok := normalizeEmail(input.Email)
	if !ok {
		http.Error(w, "enter a valid email address", http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(input.Username)
	if !validUsername(username) {
		http.Error(w, "choose a username of 3 to 30 letters, numbers, dots or underscores", http.StatusBadRequest)
		return
	}
	if problem := passwordProblem(input.Password); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	passwordHash, err := hashPassword(input.Password)
	if err != nil {
		log.Printf("hash password: %v", err)
		http.Error(w, "could not create the account", http.StatusInternalServerError)
		return
	}

	ctx := request.Context()
	tx, err := handler.Pool.Begin(ctx)
	if err != nil {
		log.Printf("begin sign-up: %v", err)
		http.Error(w, "could not create the account", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx)
	queries := handler.Queries.WithTx(tx)
	existing, err := queries.LockUserByEmail(ctx, pgtype.Text{String: email, Valid: true})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var taken bool
		taken, err = queries.UsernameTaken(ctx, username)
		if err == nil && taken {
			http.Error(w, "that username is taken; try another", http.StatusConflict)
			return
		}
		if err == nil {
			// The username is also the name shown on the person's events.
			_, err = queries.CreatePasswordUser(ctx, database.CreatePasswordUserParams{
				Email: pgtype.Text{String: email, Valid: true}, Username: pgtype.Text{String: username, Valid: true},
				DisplayName: username, PasswordHash: pgtype.Text{String: passwordHash, Valid: true},
			})
		}
	case err != nil:
		// Reported below.
	case existing.EmailVerifiedAt.Valid:
		http.Error(w, "an account with this email already exists; sign in instead", http.StatusConflict)
		return
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if isUniqueViolation(err) {
		http.Error(w, "this email or username was just taken; try again", http.StatusConflict)
		return
	}
	if err != nil {
		log.Printf("save sign-up: %v", err)
		http.Error(w, "could not create the account", http.StatusInternalServerError)
		return
	}
	if status, message := handler.sendCode(ctx, email, database.EmailCodePurposeVerifyEmail); status != 0 {
		http.Error(w, message, status)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// ResendVerification emails a new code to an account that has not verified its email.
// It always answers 204, whether or not such an account exists.
func (handler Handler) ResendVerification(w http.ResponseWriter, request *http.Request) {
	var input struct {
		Email string `json:"email"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	email, ok := normalizeEmail(input.Email)
	if !ok {
		http.Error(w, "enter a valid email address", http.StatusBadRequest)
		return
	}
	user, err := handler.Queries.GetUserByEmail(request.Context(), pgtype.Text{String: email, Valid: true})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("read user for resend: %v", err)
		http.Error(w, "could not send a code", http.StatusInternalServerError)
		return
	}
	// Rate limits and email failures are only logged: a different answer would reveal
	// that an unverified account uses this email.
	if err == nil && !user.EmailVerifiedAt.Valid {
		if status, message := handler.sendCode(request.Context(), email, database.EmailCodePurposeVerifyEmail); status != 0 {
			log.Printf("resend verification code: %d %s", status, message)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// VerifyEmail checks the emailed code, sets the password sent with it, marks the email
// verified and signs the device in. Only the inbox owner sees the code, so only they
// decide the account's password.
func (handler Handler) VerifyEmail(w http.ResponseWriter, request *http.Request) {
	var input struct {
		Email    string `json:"email"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	email, emailOK := normalizeEmail(input.Email)
	code, codeOK := normalizeCode(input.Code)
	if !emailOK || !codeOK {
		http.Error(w, "enter your email and the 6-digit code", http.StatusBadRequest)
		return
	}
	if problem := passwordProblem(input.Password); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	passwordHash, err := hashPassword(input.Password)
	if err != nil {
		log.Printf("hash password: %v", err)
		http.Error(w, "could not verify the email", http.StatusInternalServerError)
		return
	}
	ctx := request.Context()
	tx, err := handler.Pool.Begin(ctx)
	if err != nil {
		log.Printf("begin verification: %v", err)
		http.Error(w, "could not verify the email", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx)
	queries := handler.Queries.WithTx(tx)
	user, err := queries.LockUserByEmail(ctx, pgtype.Text{String: email, Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "that code is wrong or has expired", http.StatusUnauthorized)
		return
	}
	if err != nil {
		log.Printf("read user for verification: %v", err)
		http.Error(w, "could not verify the email", http.StatusInternalServerError)
		return
	}
	if status, message := handler.useCode(ctx, tx, email, code, database.EmailCodePurposeVerifyEmail); status != 0 {
		http.Error(w, message, status)
		return
	}
	err = queries.SetPasswordHash(ctx, database.SetPasswordHashParams{ID: user.ID, PasswordHash: pgtype.Text{String: passwordHash, Valid: true}})
	if err == nil {
		err = queries.MarkEmailVerified(ctx, user.ID)
	}
	var token string
	if err == nil {
		token, err = startSession(ctx, queries, user.ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		log.Printf("finish verification: %v", err)
		http.Error(w, "could not verify the email", http.StatusInternalServerError)
		return
	}
	writeSession(w, token, user, true)
}

// Login signs in with an email or username and the password. An account whose email
// is not verified yet gets a fresh code and a 403 naming the email, and the app asks
// for the code.
func (handler Handler) Login(w http.ResponseWriter, request *http.Request) {
	var input struct {
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	login := strings.TrimSpace(input.Login)
	if login == "" || input.Password == "" || len(input.Password) > 4*maxPasswordLength {
		http.Error(w, "enter your email or username and your password", http.StatusBadRequest)
		return
	}
	ctx := request.Context()
	var user database.User
	var err error
	if strings.Contains(login, "@") {
		email, ok := normalizeEmail(login)
		if !ok {
			http.Error(w, "enter a valid email address", http.StatusBadRequest)
			return
		}
		user, err = handler.Queries.GetUserByEmail(ctx, pgtype.Text{String: email, Valid: true})
	} else if validUsername(login) {
		user, err = handler.Queries.GetUserByUsername(ctx, login)
	} else {
		err = pgx.ErrNoRows
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("read user for sign-in: %v", err)
		http.Error(w, "could not sign in", http.StatusInternalServerError)
		return
	}
	// Wrong passwords count per account, so switching between its email and username
	// does not reset the limit.
	failureKey := "login:" + strings.ToLower(login)
	if err == nil {
		failureKey = "user:" + user.ID.String()
	}
	if failedLogins.blocked(failureKey) {
		http.Error(w, "too many wrong passwords; wait 15 minutes or reset your password", http.StatusTooManyRequests)
		return
	}
	// Accounts made with Google or Apple have no password; they are rejected like a wrong one.
	passwordHash := dummyPasswordHash
	if err == nil && user.PasswordHash.Valid {
		passwordHash = user.PasswordHash.String
	}
	if !passwordMatches(input.Password, passwordHash) || err != nil || !user.PasswordHash.Valid {
		failedLogins.record(failureKey)
		http.Error(w, "that sign-in and password don't match an account", http.StatusUnauthorized)
		return
	}
	failedLogins.clear(failureKey)
	// Accounts with a password always have an email; it may not be verified yet.
	if !user.EmailVerifiedAt.Valid {
		// A rate-limited resend still answers 403: the code sent moments ago works.
		if status, _ := handler.sendCode(ctx, user.Email.String, database.EmailCodePurposeVerifyEmail); status >= 500 {
			log.Printf("resend verification on sign-in failed with %d", status)
		}
		// Someone who signed in with a username needs the email to finish verifying.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(struct {
			Message string `json:"message"`
			Email   string `json:"email"`
		}{"verify your email first; we sent you a code", user.Email.String})
		return
	}
	token, err := startSession(ctx, handler.Queries, user.ID)
	if err != nil {
		log.Printf("create session: %v", err)
		http.Error(w, "could not sign in", http.StatusInternalServerError)
		return
	}
	writeSession(w, token, user, false)
}

// RequestPasswordReset emails a reset code if the email has an account. It always
// answers 204, so it cannot be used to find out who is registered.
func (handler Handler) RequestPasswordReset(w http.ResponseWriter, request *http.Request) {
	var input struct {
		Email string `json:"email"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	email, ok := normalizeEmail(input.Email)
	if !ok {
		http.Error(w, "enter a valid email address", http.StatusBadRequest)
		return
	}
	_, err := handler.Queries.GetUserByEmail(request.Context(), pgtype.Text{String: email, Valid: true})
	if err == nil {
		if status, message := handler.sendCode(request.Context(), email, database.EmailCodePurposeResetPassword); status >= 500 {
			log.Printf("send reset code: %s", message)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("read user for reset: %v", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ResetPassword sets a new password with an emailed reset code. It signs out every
// other device and signs this one in. The code also proves the email, so an
// unverified account becomes verified.
func (handler Handler) ResetPassword(w http.ResponseWriter, request *http.Request) {
	var input struct {
		Email    string `json:"email"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	email, emailOK := normalizeEmail(input.Email)
	code, codeOK := normalizeCode(input.Code)
	if !emailOK || !codeOK {
		http.Error(w, "enter your email and the 6-digit code", http.StatusBadRequest)
		return
	}
	if problem := passwordProblem(input.Password); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	passwordHash, err := hashPassword(input.Password)
	if err != nil {
		log.Printf("hash password: %v", err)
		http.Error(w, "could not reset the password", http.StatusInternalServerError)
		return
	}
	ctx := request.Context()
	tx, err := handler.Pool.Begin(ctx)
	if err != nil {
		log.Printf("begin reset: %v", err)
		http.Error(w, "could not reset the password", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx)
	queries := handler.Queries.WithTx(tx)
	user, err := queries.LockUserByEmail(ctx, pgtype.Text{String: email, Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "that code is wrong or has expired", http.StatusUnauthorized)
		return
	}
	if err != nil {
		log.Printf("read user for reset: %v", err)
		http.Error(w, "could not reset the password", http.StatusInternalServerError)
		return
	}
	if status, message := handler.useCode(ctx, tx, email, code, database.EmailCodePurposeResetPassword); status != 0 {
		http.Error(w, message, status)
		return
	}
	err = queries.SetPasswordHash(ctx, database.SetPasswordHashParams{ID: user.ID, PasswordHash: pgtype.Text{String: passwordHash, Valid: true}})
	if err == nil {
		err = queries.MarkEmailVerified(ctx, user.ID)
	}
	if err == nil {
		err = queries.RevokeUserSessions(ctx, user.ID)
	}
	var token string
	if err == nil {
		token, err = startSession(ctx, queries, user.ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		log.Printf("finish reset: %v", err)
		http.Error(w, "could not reset the password", http.StatusInternalServerError)
		return
	}
	writeSession(w, token, user, false)
}

// Logout ends this device's session. It succeeds even if the session was already gone.
func (handler Handler) Logout(w http.ResponseWriter, request *http.Request) {
	if token := bearerToken(request); token != "" {
		if err := handler.Queries.RevokeSession(request.Context(), hashToken(token)); err != nil {
			log.Printf("revoke session: %v", err)
			http.Error(w, "could not sign out", http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// sendCode stores and emails a new code, enforcing the resend wait and hourly limit.
// It returns an HTTP status and message when it could not send, or 0 when it did.
func (handler Handler) sendCode(ctx context.Context, email string, purpose database.EmailCodePurpose) (int, string) {
	tx, err := handler.Pool.Begin(ctx)
	if err != nil {
		log.Printf("begin sending code: %v", err)
		return http.StatusInternalServerError, "could not send a code"
	}
	defer tx.Rollback(ctx)
	queries := handler.Queries.WithTx(tx)
	err = queries.LockEmailCodes(ctx, database.LockEmailCodesParams{Email: email, Purpose: string(purpose)})
	var recent int64
	if err == nil {
		recent, err = queries.CountRecentEmailCodes(ctx, database.CountRecentEmailCodesParams{
			Email: email, Purpose: purpose, Since: timestamp(time.Now().Add(-resendWait)),
		})
	}
	if err == nil && recent > 0 {
		return http.StatusTooManyRequests, "wait a few seconds before asking for another code"
	}
	if err == nil {
		recent, err = queries.CountRecentEmailCodes(ctx, database.CountRecentEmailCodesParams{
			Email: email, Purpose: purpose, Since: timestamp(time.Now().Add(-time.Hour)),
		})
	}
	if err != nil {
		log.Printf("count email codes: %v", err)
		return http.StatusInternalServerError, "could not send a code"
	}
	if recent >= maxCodesPerHour {
		return http.StatusTooManyRequests, "too many codes for this email; try again in an hour"
	}
	code, err := newCode()
	if err != nil {
		log.Printf("generate code: %v", err)
		return http.StatusInternalServerError, "could not send a code"
	}
	err = queries.CreateEmailCode(ctx, database.CreateEmailCodeParams{
		Email: email, Purpose: purpose, CodeHash: handler.hashCode(email, purpose, code),
		ExpiresAt: timestamp(time.Now().Add(codeLifetime)),
	})
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		log.Printf("save code: %v", err)
		return http.StatusInternalServerError, "could not send a code"
	}
	if err = handler.Sender.SendCode(ctx, email, code, purpose); err != nil {
		log.Printf("send code: %v", err)
		return http.StatusBadGateway, "could not send the email; try again"
	}
	return 0, ""
}

// useCode checks a code inside tx and, if it matches, uses up every outstanding code
// for the email and purpose. A wrong code is counted and committed on its own, which
// ends tx. It returns an HTTP status and message on failure, or 0 on success.
func (handler Handler) useCode(ctx context.Context, tx pgx.Tx, email, code string, purpose database.EmailCodePurpose) (int, string) {
	queries := handler.Queries.WithTx(tx)
	saved, err := queries.LockLatestEmailCode(ctx, database.LockLatestEmailCodeParams{Email: email, Purpose: purpose})
	if errors.Is(err, pgx.ErrNoRows) {
		return http.StatusUnauthorized, "that code is wrong or has expired"
	}
	if err != nil {
		log.Printf("read code: %v", err)
		return http.StatusInternalServerError, "could not check the code"
	}
	if saved.FailedAttempts >= maxFailedAttempts {
		return http.StatusTooManyRequests, "too many wrong tries; ask for a new code"
	}
	if !hmac.Equal(saved.CodeHash, handler.hashCode(email, purpose, code)) {
		if err = queries.RecordFailedEmailCode(ctx, saved.ID); err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			log.Printf("record failed code: %v", err)
		}
		return http.StatusUnauthorized, "that code is wrong or has expired"
	}
	if err = queries.ConsumeEmailCodes(ctx, database.ConsumeEmailCodesParams{Email: email, Purpose: purpose}); err != nil {
		log.Printf("consume codes: %v", err)
		return http.StatusInternalServerError, "could not check the code"
	}
	return 0, ""
}

// startSession creates a session for user and returns its token, which is shown to
// the device once and stored only as a hash.
func startSession(ctx context.Context, queries *database.Queries, user pgtype.UUID) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	err = queries.CreateSession(ctx, database.CreateSessionParams{
		UserID: user, TokenHash: hashToken(token), ExpiresAt: timestamp(time.Now().Add(sessionLifetime)),
	})
	return token, err
}

// writeSession answers a successful sign-in with the session token and the user.
func writeSession(w http.ResponseWriter, token string, user database.User, isNewUser bool) {
	type sessionUser struct {
		ID          pgtype.UUID `json:"id"`
		DisplayName string      `json:"display_name"`
		Username    *string     `json:"username"`
		Email       *string     `json:"email"`
	}
	var email, username *string
	if user.Email.Valid {
		email = &user.Email.String
	}
	if user.Username.Valid {
		username = &user.Username.String
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Token     string      `json:"token"`
		IsNewUser bool        `json:"is_new_user"`
		User      sessionUser `json:"user"`
	}{token, isNewUser, sessionUser{user.ID, user.DisplayName, username, email}})
}

// passwordProblem explains why a new password is not accepted, or returns "".
func passwordProblem(password string) string {
	length := utf8.RuneCountInString(password)
	if length < minPasswordLength {
		return fmt.Sprintf("use at least %d characters for your password", minPasswordLength)
	}
	if length > maxPasswordLength {
		return fmt.Sprintf("use at most %d characters for your password", maxPasswordLength)
	}
	if strings.TrimSpace(password) == "" {
		return "a password can't be only spaces"
	}
	return ""
}

func decodeOne(w http.ResponseWriter, request *http.Request, input any) bool {
	request.Body = http.MaxBytesReader(w, request.Body, 8192)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return false
	}
	return true
}

// normalizeEmail lower-cases and trims an address and checks its basic shape. The
// emailed code proves the address works, so this only rejects obvious typos.
func normalizeEmail(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	local, domain, found := strings.Cut(email, "@")
	if !found || local == "" || len(email) > 254 || strings.ContainsAny(email, " \t\r\n,;<>\"") ||
		strings.Contains(domain, "@") || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", false
	}
	return email, true
}

// validUsername accepts 3 to 30 letters, numbers, dots and underscores, the same rule
// the database enforces. Usernames are unique ignoring case.
func validUsername(username string) bool {
	if len(username) < 3 || len(username) > 30 {
		return false
	}
	for _, character := range username {
		if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '.' || character == '_') {
			return false
		}
	}
	return true
}

// normalizeCode accepts a 6-digit code, ignoring spaces a user may have typed or pasted.
func normalizeCode(raw string) (string, bool) {
	code := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return "", false
	}
	return code, true
}

// nameFromEmail suggests a display name, e.g. "ali.awan3032@…" becomes "Ali Awan".
// Used when Google or Apple does not share a name.
func nameFromEmail(email string) string {
	local, _, _ := strings.Cut(email, "@")
	local, _, _ = strings.Cut(local, "+")
	var words []string
	for _, part := range strings.FieldsFunc(local, func(r rune) bool { return r == '.' || r == '_' || r == '-' }) {
		part = strings.TrimRightFunc(part, unicode.IsDigit)
		if part == "" {
			continue
		}
		first, size := utf8.DecodeRuneInString(part)
		words = append(words, string(unicode.ToUpper(first))+part[size:])
	}
	name := strings.Join(words, " ")
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return "Player"
	}
	return name
}

func newCode() (string, error) {
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", number.Int64()), nil
}

func newToken() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(random), nil
}

// hashCode keys the code to its email and purpose, so a verification code cannot
// be used to reset a password.
func (handler Handler) hashCode(email string, purpose database.EmailCodePurpose, code string) []byte {
	mac := hmac.New(sha256.New, handler.Secret)
	mac.Write([]byte(string(purpose) + "\x00" + email + "\x00" + code))
	return mac.Sum(nil)
}

func isUniqueViolation(err error) bool {
	var postgresError *pgconn.PgError
	return errors.As(err, &postgresError) && postgresError.Code == "23505"
}

func timestamp(at time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: at, Valid: true}
}
