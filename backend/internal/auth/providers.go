package auth

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"joinme/backend/internal/database"
)

// ProviderAccount is what a verified Google or Apple ID token says about its account.
type ProviderAccount struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
}

// ProviderVerifier checks an ID token's signature, issuer, audience and expiry.
type ProviderVerifier func(ctx context.Context, idToken string) (ProviderAccount, error)

// NewGoogleVerifier accepts ID tokens Google issued to one of our OAuth client IDs
// (the app's iOS, Android and web clients). Google's signing keys are fetched on first use.
func NewGoogleVerifier(clientIDs []string) ProviderVerifier {
	keys := oidc.NewRemoteKeySet(context.Background(), "https://www.googleapis.com/oauth2/v3/certs")
	// Google issues tokens with either issuer spelling, so the issuer is checked below.
	verifier := oidc.NewVerifier("https://accounts.google.com", keys, &oidc.Config{SkipClientIDCheck: true, SkipIssuerCheck: true})
	return func(ctx context.Context, idToken string) (ProviderAccount, error) {
		token, err := verifier.Verify(ctx, idToken)
		if err != nil {
			return ProviderAccount{}, err
		}
		if token.Issuer != "https://accounts.google.com" && token.Issuer != "accounts.google.com" {
			return ProviderAccount{}, fmt.Errorf("unexpected issuer %q", token.Issuer)
		}
		if !audienceAllowed(token.Audience, clientIDs) {
			return ProviderAccount{}, fmt.Errorf("token is for another app: %v", token.Audience)
		}
		var claims struct {
			Email         string `json:"email"`
			EmailVerified bool   `json:"email_verified"`
			Name          string `json:"name"`
		}
		if err = token.Claims(&claims); err != nil {
			return ProviderAccount{}, err
		}
		return ProviderAccount{Subject: token.Subject, Email: claims.Email, EmailVerified: claims.EmailVerified, Name: claims.Name}, nil
	}
}

// NewAppleVerifier accepts identity tokens Apple issued to one of our client IDs (the
// iOS bundle ID). Apple never puts the person's name in the token; the app sends it.
func NewAppleVerifier(clientIDs []string) ProviderVerifier {
	keys := oidc.NewRemoteKeySet(context.Background(), "https://appleid.apple.com/auth/keys")
	verifier := oidc.NewVerifier("https://appleid.apple.com", keys, &oidc.Config{SkipClientIDCheck: true})
	return func(ctx context.Context, idToken string) (ProviderAccount, error) {
		token, err := verifier.Verify(ctx, idToken)
		if err != nil {
			return ProviderAccount{}, err
		}
		if !audienceAllowed(token.Audience, clientIDs) {
			return ProviderAccount{}, fmt.Errorf("token is for another app: %v", token.Audience)
		}
		// Apple sends email_verified as either a boolean or the string "true".
		var claims struct {
			Email         string `json:"email"`
			EmailVerified any    `json:"email_verified"`
		}
		if err = token.Claims(&claims); err != nil {
			return ProviderAccount{}, err
		}
		verified := claims.EmailVerified == true || claims.EmailVerified == "true"
		return ProviderAccount{Subject: token.Subject, Email: claims.Email, EmailVerified: verified}, nil
	}
}

func audienceAllowed(audience, clientIDs []string) bool {
	for _, clientID := range clientIDs {
		if slices.Contains(audience, clientID) {
			return true
		}
	}
	return false
}

// SignInWithGoogle signs in with an ID token from Google Sign-In on the phone.
func (handler Handler) SignInWithGoogle(w http.ResponseWriter, request *http.Request) {
	var input struct {
		IDToken string `json:"id_token"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	handler.signInWithProvider(w, request, database.AuthProviderGoogle, handler.VerifyGoogle, input.IDToken, "")
}

// SignInWithApple signs in with an identity token from Sign in with Apple. Apple gives
// the app the person's name only the first time, so the app passes it along.
func (handler Handler) SignInWithApple(w http.ResponseWriter, request *http.Request) {
	var input struct {
		IdentityToken string `json:"identity_token"`
		DisplayName   string `json:"display_name"`
	}
	if !decodeOne(w, request, &input) {
		return
	}
	handler.signInWithProvider(w, request, database.AuthProviderApple, handler.VerifyApple, input.IdentityToken, input.DisplayName)
}

// signInWithProvider finds the account linked to a Google or Apple identity, links
// the identity to the account with the same verified email, or creates an account.
func (handler Handler) signInWithProvider(w http.ResponseWriter, request *http.Request, provider database.AuthProvider,
	verify ProviderVerifier, idToken, nameFromApp string) {
	if verify == nil {
		http.Error(w, fmt.Sprintf("sign-in with %s is not set up on this server", provider), http.StatusServiceUnavailable)
		return
	}
	ctx := request.Context()
	account, err := verify(ctx, idToken)
	if err != nil {
		log.Printf("%s token rejected: %v", provider, err)
		http.Error(w, fmt.Sprintf("%s sign-in failed; try again", provider), http.StatusUnauthorized)
		return
	}
	email, hasEmail := normalizeEmail(account.Email)
	hasEmail = hasEmail && account.EmailVerified
	if provider == database.AuthProviderGoogle && !hasEmail {
		http.Error(w, "Google didn't confirm an email for this account", http.StatusUnauthorized)
		return
	}
	name := strings.TrimSpace(nameFromApp)
	if name == "" {
		name = strings.TrimSpace(account.Name)
	}
	if name == "" && hasEmail {
		name = nameFromEmail(email)
	}
	if name == "" || utf8.RuneCountInString(name) > 100 {
		name = "Player"
	}

	tx, err := handler.Pool.Begin(ctx)
	if err != nil {
		log.Printf("begin %s sign-in: %v", provider, err)
		http.Error(w, "could not sign in", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx)
	queries := handler.Queries.WithTx(tx)
	isNew := false
	user, err := queries.GetIdentityUser(ctx, database.GetIdentityUserParams{Provider: provider, Subject: account.Subject})
	if errors.Is(err, pgx.ErrNoRows) && hasEmail {
		user, err = queries.LockUserByEmail(ctx, pgtype.Text{String: email, Valid: true})
		if err == nil && !user.EmailVerifiedAt.Valid {
			// Whoever signed up with this email never proved they own it; the provider
			// just did. Their password is dropped so they cannot get into this account.
			err = queries.SetPasswordHash(ctx, database.SetPasswordHashParams{ID: user.ID})
			if err == nil {
				err = queries.MarkEmailVerified(ctx, user.ID)
			}
		}
		if errors.Is(err, pgx.ErrNoRows) {
			isNew = true
			var username string
			username, err = availableUsername(ctx, queries, strings.SplitN(email, "@", 2)[0])
			if err == nil {
				user, err = queries.CreateVerifiedUser(ctx, database.CreateVerifiedUserParams{
					Email: pgtype.Text{String: email, Valid: true}, Username: pgtype.Text{String: username, Valid: true},
					DisplayName: name,
				})
			}
		}
		if err == nil {
			err = queries.CreateIdentity(ctx, database.CreateIdentityParams{
				UserID: user.ID, Provider: provider, Subject: account.Subject, Email: pgtype.Text{String: email, Valid: true},
			})
		}
	} else if errors.Is(err, pgx.ErrNoRows) {
		// An Apple account that hides its email.
		isNew = true
		var username string
		username, err = availableUsername(ctx, queries, name)
		if err == nil {
			user, err = queries.CreateUserWithoutEmail(ctx, database.CreateUserWithoutEmailParams{
				Username: pgtype.Text{String: username, Valid: true}, DisplayName: name,
			})
		}
		if err == nil {
			err = queries.CreateIdentity(ctx, database.CreateIdentityParams{UserID: user.ID, Provider: provider, Subject: account.Subject})
		}
	}
	var token string
	if err == nil {
		token, err = startSession(ctx, queries, user.ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if isUniqueViolation(err) {
		// Another sign-in for the same account finished first; the next try finds it.
		http.Error(w, "sign-in collided with another attempt; try again", http.StatusConflict)
		return
	}
	if err != nil {
		log.Printf("finish %s sign-in: %v", provider, err)
		http.Error(w, "could not sign in", http.StatusInternalServerError)
		return
	}
	writeSession(w, token, user, isNew)
}

// availableUsername turns a name or email's local part into a free username for an
// account made with Google or Apple: "Ali Awan" becomes "ali.awan", then "ali.awan2"
// and so on if taken. People can sign in with it if they later set a password.
func availableUsername(ctx context.Context, queries *database.Queries, seed string) (string, error) {
	var base strings.Builder
	for _, character := range strings.ToLower(strings.TrimSpace(seed)) {
		switch {
		case character >= 'a' && character <= 'z', character >= '0' && character <= '9', character == '.', character == '_':
			base.WriteRune(character)
		case character == ' ' || character == '-':
			base.WriteRune('.')
		}
	}
	candidate := strings.Trim(base.String(), "._")
	if len(candidate) > 24 {
		candidate = candidate[:24]
	}
	if len(candidate) < 3 {
		candidate = "player"
	}
	username := candidate
	for number := 2; ; number++ {
		taken, err := queries.UsernameTaken(ctx, username)
		if err != nil || !taken {
			return username, err
		}
		if number > 1000 {
			return "", fmt.Errorf("no free username near %q", candidate)
		}
		username = fmt.Sprintf("%s%d", candidate, number)
	}
}
