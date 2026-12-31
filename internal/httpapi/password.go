package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"pumpflow/internal/auth"
)

func (a *API) changePassword(w http.ResponseWriter, r *http.Request, u auth.User) {
	var input struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
		Confirm string `json:"confirm_password"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.New != input.Confirm {
		failure(w, 400, "new passwords do not match")
		return
	}
	if err := auth.ValidatePassword(input.New); err != nil {
		failure(w, 400, err.Error())
		return
	}
	cookie, err := r.Cookie("pumpflow_session")
	if err != nil {
		failure(w, 401, "session expired; sign in again")
		return
	}
	err = a.Auth.ChangePassword(r.Context(), u, cookie.Value, input.Current, input.New, auth.ClientIP(r, a.Auth.TrustedProxies))
	switch {
	case errors.Is(err, auth.ErrCurrentPassword):
		failure(w, 400, err.Error())
	case errors.Is(err, auth.ErrPasswordRateLimit):
		w.Header().Set("Retry-After", "900")
		failure(w, 429, err.Error())
	case errors.Is(err, auth.ErrPasswordSession):
		failure(w, 401, err.Error())
	case err != nil:
		slog.Error("change password failed", "error", err)
		failure(w, 500, "could not update password")
	default:
		respond(w, 200, map[string]bool{"ok": true})
	}
}
