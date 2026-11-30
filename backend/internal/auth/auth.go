// Package auth signs people in with an emailed one-time code and identifies them on
// each request by a session token sent as "Authorization: Bearer <token>".
package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"joinme/backend/internal/database"
)

type contextKey struct{}

// UserID returns the signed-in user for this request, or an invalid UUID when nobody is.
func UserID(ctx context.Context) pgtype.UUID {
	user, _ := ctx.Value(contextKey{}).(pgtype.UUID)
	return user
}

// WithUser marks a context as signed in as user. Used by the middleware and by tests.
func WithUser(ctx context.Context, user pgtype.UUID) context.Context {
	return context.WithValue(ctx, contextKey{}, user)
}

// AsUser serves next as if user had signed in. For tests.
func AsUser(user pgtype.UUID, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		next.ServeHTTP(w, request.WithContext(WithUser(request.Context(), user)))
	})
}

// A session's last-used time is only rewritten this often, so requests stay read-only.
const touchInterval = time.Hour

// Require rejects requests without a valid session and passes the user to next.
func Require(queries *database.Queries, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		token := bearerToken(request)
		if token == "" {
			http.Error(w, "sign in required", http.StatusUnauthorized)
			return
		}
		session, err := queries.GetSessionUser(request.Context(), hashToken(token))
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "sign in required", http.StatusUnauthorized)
			return
		}
		if err != nil {
			log.Printf("read session: %v", err)
			http.Error(w, "could not check sign-in", http.StatusInternalServerError)
			return
		}
		if time.Since(session.LastUsedAt.Time) > touchInterval {
			if err = queries.TouchSession(request.Context(), session.ID); err != nil {
				log.Printf("touch session: %v", err)
			}
		}
		next.ServeHTTP(w, request.WithContext(WithUser(request.Context(), session.UserID)))
	})
}

// bearerToken reads the session token from the Authorization header. WebSocket and
// long-poll requests from the app send the same header.
func bearerToken(request *http.Request) string {
	header := request.Header.Get("Authorization")
	token, found := strings.CutPrefix(header, "Bearer ")
	if !found {
		return ""
	}
	return strings.TrimSpace(token)
}

// Session tokens are long and random, so a plain SHA-256 is enough to store them.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
