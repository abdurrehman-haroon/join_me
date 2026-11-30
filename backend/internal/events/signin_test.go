package events

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"joinme/backend/internal/auth"
)

// signedIn marks a request as made by user, as the sign-in middleware does in the app.
func signedIn(request *http.Request, user pgtype.UUID) *http.Request {
	return request.WithContext(auth.WithUser(request.Context(), user))
}
