package routes

import (
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/manassp21/drivex/backend/database"
	"github.com/manassp21/drivex/backend/internal/auth"
)

const (
	refreshCookie = "refresh_token"
	refreshTTL    = 7 * 24 * time.Hour
	cookiePath    = "/api/auth"
)

func setRefreshCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookie,
		Value:    token,
		Path:     cookiePath,
		Expires:  expires,
		HttpOnly: true,
		Secure:   os.Getenv("COOKIE_SECURE") == "true",
		SameSite: http.SameSiteStrictMode,
	})
}

func clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookie,
		Value:    "",
		Path:     cookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   os.Getenv("COOKIE_SECURE") == "true",
		SameSite: http.SameSiteStrictMode,
	})
}

func issueSession(w http.ResponseWriter, r *http.Request, userID string) (string, error) {
	access, err := auth.GenerateAccessToken(userID)
	if err != nil {
		return "", err
	}
	refresh, hash, err := auth.NewRefreshToken()
	if err != nil {
		return "", err
	}
	expires := time.Now().Add(refreshTTL)
	if err := database.CreateRefreshToken(r.Context(), userID, hash, expires); err != nil {
		return "", err
	}
	setRefreshCookie(w, refresh, expires)
	return access, nil
}

func refreshHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	c, err := r.Cookie(refreshCookie)
	if err != nil || c.Value == "" {
		http.Error(w, "invalid session", http.StatusUnauthorized)
		return
	}

	newToken, newHash, err := auth.NewRefreshToken()
	if err != nil {
		log.Println("refresh token gen error:", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	expires := time.Now().Add(refreshTTL)

	userID, err := database.RotateRefreshToken(r.Context(), auth.HashRefreshToken(c.Value), newHash, expires)
	if err != nil {
		switch {
		case errors.Is(err, database.ErrTokenReuse):
			log.Println("SECURITY: refresh token reuse detected, session revoked")
			clearRefreshCookie(w)
			http.Error(w, "invalid session", http.StatusUnauthorized)
		case errors.Is(err, database.ErrInvalidToken):
			clearRefreshCookie(w)
			http.Error(w, "invalid session", http.StatusUnauthorized)
		default:
			log.Println("rotate error:", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}

	access, err := auth.GenerateAccessToken(userID)
	if err != nil {
		log.Println("access token error:", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	setRefreshCookie(w, newToken, expires)
	writeJSON(w, http.StatusOK, map[string]any{
		"token":      access,
		"expires_in": int(auth.AccessTTL.Seconds()),
	})
}

func logoutHandler(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(refreshCookie); err == nil && c.Value != "" {
		if err := database.RevokeRefreshToken(r.Context(), auth.HashRefreshToken(c.Value)); err != nil {
			log.Println("logout revoke error:", err)
		}
	}
	clearRefreshCookie(w)
	w.WriteHeader(http.StatusNoContent)
}